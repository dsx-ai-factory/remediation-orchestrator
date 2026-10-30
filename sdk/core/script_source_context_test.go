// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/pgxstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

type scriptContextRecordingStore struct {
	store.Store
	contexts         []context.Context
	cancelDependency context.CancelFunc
}

func (s *scriptContextRecordingStore) GetLatestVersionOfScript(ctx context.Context, name string) (*scriptrt.Script, error) {
	s.contexts = append(s.contexts, ctx)
	if name == "repair.star" && s.cancelDependency != nil {
		s.cancelDependency()
	}
	return s.Store.GetLatestVersionOfScript(ctx, name)
}

func (s *scriptContextRecordingStore) GetScript(ctx context.Context, id uuid.UUID) (*scriptrt.Script, error) {
	s.contexts = append(s.contexts, ctx)
	return s.Store.GetScript(ctx, id)
}

func TestCoreScriptSourcesPreserveTenantContext(t *testing.T) {
	logger := slogt.New(t)
	rt := scriptrt.NewRuntimeWithModules(logger, testScheduleRegistrar())
	pool := dbtest.NewMaestroTestDB(t)
	db, cleanup, err := pgxstore.NewPGXStore(t.Context(), pool.Config().ConnString(), rt, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)

	activeTenant := uuid.New()
	otherTenant := uuid.New()
	for _, id := range []uuid.UUID{activeTenant, tenant.DefaultTenantUUID, otherTenant} {
		_, insertErr := pool.Exec(t.Context(), `INSERT INTO tenants (uuid, id, status)
            VALUES (@uuid, @id, 'active') ON CONFLICT (uuid) DO NOTHING`,
			pgx.NamedArgs{"uuid": id, "id": "test-" + id.String()})
		if insertErr != nil {
			t.Fatal(insertErr)
		}
	}
	activityCtx := tenantcontext.WithTenantIDInContext(
		tenantcontext.WithTenantUUIDInContext(t.Context(), activeTenant.String()), "test-active")
	root, err := db.AddNewScript(activityCtx, "child.star", `load("verification.star", "verify")
def child():
    return verify()
testmod.register(child)
`, store.DefaultUser)
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string]string{
		"verification.star": "load(\"repair.star\", \"latest_verification\")\ndef verify():\n    return latest_verification()\n",
		"repair.star":       "def latest_verification():\n    return \"tenant-result\"\n",
	} {
		if _, err := db.AddNewScript(activityCtx, name, contents, store.DefaultUser); err != nil {
			t.Fatal(err)
		}
	}

	paths := []struct {
		name      string
		load      func(context.Context, *Maestro) error
		wantReads int
	}{
		{"validation latest", func(ctx context.Context, m *Maestro) error {
			_, err := (&activities{store: m.Store, maestro: m}).validateWorkflowExecution(ctx, validateWorkflowArgs{
				ScriptName: root.Name, WorkflowName: "child", WorkflowID: "child-id",
			})
			return err
		}, 3},
		{"validation script ID", func(ctx context.Context, m *Maestro) error {
			_, err := (&activities{store: m.Store, maestro: m}).validateWorkflowExecution(ctx, validateWorkflowArgs{
				ScriptName: root.Name, ScriptID: &root.ID, WorkflowName: "child", WorkflowID: "child-id",
			})
			return err
		}, 3},
		{"request preparation", func(ctx context.Context, m *Maestro) error {
			_, err := m.prepareWorkflowExecutionFromScript(ctx, root, "child", "child-id", nil, tenant.ConfigRef{})
			return err
		}, 2},
	}

	for _, conflictTenant := range []uuid.UUID{tenant.DefaultTenantUUID, otherTenant} {
		// A newer same-named script makes an unscoped lookup select the wrong tenant.
		conflictCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), conflictTenant.String())
		if _, err := db.AddNewScript(conflictCtx, "repair.star", "old_value = True\n", store.DefaultUser); err != nil {
			t.Fatal(err)
		}
		newest, err := db.GetLatestVersionOfScript(t.Context(), "repair.star")
		if err != nil || newest.TenantUUID != conflictTenant {
			t.Fatalf("unscoped lookup = %+v, %v; want tenant %s", newest, err, conflictTenant)
		}
		for _, path := range paths {
			for _, cancelDependency := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/cancel=%t", conflictTenant, path.name, cancelDependency), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(activityCtx, time.Minute)
					defer cancel()
					recording := &scriptContextRecordingStore{Store: db}
					if cancelDependency {
						recording.cancelDependency = cancel
					}
					m := &Maestro{
						Store: recording, Runtime: rt, metrics: NewMetrics(),
						Client:                 &fakeTemporalClient{describeErr: serviceerror.NewNotFound("not found")},
						TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
						tenantRuntimeBuilder:   func(context.Context, string) (*scriptrt.Runtime, error) { return rt, nil },
					}
					err := path.load(ctx, m)
					if cancelDependency {
						if !errors.Is(err, context.Canceled) {
							t.Errorf("load error = %v, want context.Canceled", err)
						}
					} else if err != nil {
						t.Errorf("load error = %v", err)
					}
					if len(recording.contexts) != path.wantReads {
						t.Fatalf("script reads = %d, want %d", len(recording.contexts), path.wantReads)
					}
					for i, got := range recording.contexts {
						if got != ctx {
							t.Errorf("script read %d lost the caller context (tenant = %v)", i, tenantcontext.ResolveUUIDFromContext(got))
						}
					}
				})
			}
		}
	}
}

func TestExecuteFnDoesNotReloadTheScript(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	var suite testsuite.WorkflowTestSuite
	suite.SetMetricsHandler(opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{
		Meter: sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"),
	}))
	env := suite.NewTestActivityEnvironment()

	rt := scriptrt.NewRuntime(slogt.New(t))
	session, err := rt.LoadScript(
		&scriptrt.Script{Name: "callback.star", Contents: "load(\"verification.star\", \"verify\")\ndef callback():\n    return verify()\ndef failing_callback():\n    fail(\"callback failed\")\n"},
		scriptrt.WithDependencyScripts(map[string]*scriptrt.Script{
			"verification.star": {Name: "verification.star", Contents: "def verify():\n    return \"dependency-result\"\n"},
		}),
	)
	if err != nil {
		t.Fatal(err)
	}
	// The nil Store fails the call on any script read.
	m := &Maestro{Runtime: rt}
	env.RegisterActivityWithOptions(func(ctx context.Context, name string) (any, error) {
		fn, globalErr := session.GetGlobal(name)
		if globalErr != nil {
			return nil, globalErr
		}
		handle, executeErr := m.ExecuteFn(ctx, fn.(*starlark.Function), nil)
		if executeErr != nil {
			return nil, executeErr
		}
		return handle.Value(), nil
	}, activity.RegisterOptions{Name: "execute_fn"})

	value, err := env.ExecuteActivity("execute_fn", "callback")
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := value.Get(&got); err != nil {
		t.Fatal(err)
	}
	if got != "dependency-result" {
		t.Errorf("result = %q, want %q", got, "dependency-result")
	}
	if _, failErr := env.ExecuteActivity("execute_fn", "failing_callback"); failErr == nil || !strings.Contains(failErr.Error(), "runtime: failed to call function") {
		t.Errorf("failing_callback error = %v, want a function call failure", failErr)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	want := map[string]map[string]int64{
		scriptrt.MetricStarlarkFunctionCallsTotal:  {"callback": 1, "failing_callback": 1},
		scriptrt.MetricStarlarkFunctionCallsFailed: {"failing_callback": 1},
	}
	calls := map[string]map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, metric := range sm.Metrics {
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if _, wanted := want[metric.Name]; !ok || !wanted {
				continue
			}
			if calls[metric.Name] == nil {
				calls[metric.Name] = map[string]int64{}
			}
			for _, dp := range sum.DataPoints {
				function, _ := dp.Attributes.Value("function")
				calls[metric.Name][function.AsString()] += dp.Value
			}
		}
	}
	for name, wantCalls := range want {
		if !maps.Equal(calls[name], wantCalls) {
			t.Errorf("%s by function = %v, want %v", name, calls[name], wantCalls)
		}
	}
}
