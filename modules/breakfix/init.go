// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct(ModuleName, func(cfg *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		var runtime *orchestration.ControllerRuntime
		if !infra.MetadataOnly {
			if infra.Pool == nil {
				return nil, fmt.Errorf("breakfix execution requires a database pool")
			}
			runtime = &orchestration.ControllerRuntime{
				Graph: knowledge.New(infra.Pool), Store: infra.Store, Runs: orchestration.NewRunStore(infra.Pool),
				WorkflowExecutor: infra.TenantWorkflowExecutor,
				ExecuteWorkflow: func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
					return infra.MaestroCtx(ctx, w).ExecuteWorkflow(ctx, req)
				},
			}
		}
		return NewModule(cfg, w, runtime)
	})
	// Timing settings use the loader's TOML parser; a dedicated onboarding form
	// can be introduced when repair configuration grows beyond these limits.
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{})
}
