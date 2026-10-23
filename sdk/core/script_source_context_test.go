// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"
	"go.temporal.io/api/serviceerror"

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
		{"function execution", func(ctx context.Context, m *Maestro) error {
			session, err := rt.LoadScript(&scriptrt.Script{Name: "callback.star", Contents: "def callback(): return None\n"})
			if err != nil {
				return err
			}
			fn, err := session.GetGlobal("callback")
			if err != nil {
				return err
			}
			_, err = m.ExecuteFnForScript(ctx, root.ID, fn.(*starlark.Function), nil)
			return err
		}, 3},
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
