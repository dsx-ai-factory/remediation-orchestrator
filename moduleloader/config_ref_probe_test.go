// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type (
	changingProbeGetter struct{ calls, pins int }
	configProbeResult   struct{ Changed bool }
)

func (g *changingProbeGetter) GetDynamicConfigSnapshot(context.Context, string) (*tenant.ConfigSnapshot, error) {
	g.calls++
	return &tenant.ConfigSnapshot{ConfigRef: tenant.ConfigRef{ConfigID: int64(g.calls), ConfigSHA: "config"}, ConfigTOML: "[modules.probe]\n"}, nil
}

func (g *changingProbeGetter) GetDynamicConfigSnapshotByRef(_ context.Context, _ string, ref tenant.ConfigRef) (*tenant.ConfigSnapshot, error) {
	g.pins++
	return &tenant.ConfigSnapshot{ConfigRef: ref, ConfigTOML: "[modules.probe]\n"}, nil
}

func TestDynamicActivityConfigRefChangeUsesDispatchSnapshot(t *testing.T) {
	getter := new(changingProbeGetter)
	infra := ModuleInfra{Infra: modules.Infra{Logger: slogt.New(t), TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}}
	construct := NewModuleSpecNoConfig("probe", func(_ *ParsedTOMLConfig, _ ModuleInfra, _ *modules.Loader, w worker.Worker) (scriptrt.Module, error) {
		w.RegisterActivity("probe/check", func(ctx context.Context, _ struct{}) (*configProbeResult, error) {
			changed, err := tenant.ConfigRefChanged(ctx)
			return &configProbeResult{Changed: changed}, err
		})
		return scriptrt.ModuleFunc("config probe", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict { return nil }), nil
	})
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterDynamicActivity(DynamicActivityDefinition(getter, infra, WithAdditionalModuleSpec(construct)), activity.DynamicRegisterOptions{})
	result, err := env.ExecuteActivity("probe/check", struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	var got configProbeResult
	if err := result.Get(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Changed || getter.calls != 2 {
		t.Fatalf("change=%t snapshot reads=%d, want change after dispatch-time ref", got.Changed, getter.calls)
	}

	pinned := suite.NewTestWorkflowEnvironment()
	pinned.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	pinned.RegisterDynamicActivity(DynamicActivityDefinition(getter, infra, WithAdditionalModuleSpec(construct)), activity.DynamicRegisterOptions{})
	checkPinned := func(ctx workflow.Context) (configProbeResult, error) {
		ctx = tenantcontext.WithConfigRef(ctx, tenant.ConfigRef{ConfigID: 10, ConfigSHA: "draft"})
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second})
		var result configProbeResult
		err := workflow.ExecuteActivity(ctx, "probe/check", struct{}{}).Get(ctx, &result)
		return result, err
	}
	pinned.ExecuteWorkflow(checkPinned)
	if err := pinned.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if err := pinned.GetWorkflowResult(&got); err != nil {
		t.Fatal(err)
	}
	if got.Changed || getter.pins != 2 || getter.calls != 2 {
		t.Fatalf("pinned change=%t pinned reads=%d active reads=%d, want false, 2, 2", got.Changed, getter.pins, getter.calls)
	}
}
