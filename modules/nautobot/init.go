// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nautobot

import (
	"context"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func init() {
	modules.RegisterConstruct(moduleName, func(cfg *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return infra.MaestroCtx(ctx, w).ExecuteWorkflow(ctx, req)
		}
		executeFnForScript := func(ctx context.Context, scriptID uuid.UUID, fn *starlark.Function, args map[string]any) (*scriptrt.ExecuteHandle, error) {
			return infra.MaestroCtx(ctx, w).ExecuteFnForScript(ctx, scriptID, fn, args)
		}
		// TODO: give the callback launcher an activity-context task queue fallback.
		// w.TaskQueue() is empty under the capturing worker, so a callback started
		// from a tenant runtime cannot start its workflow.
		return NewModule(cfg, w, infra.Store, infra.Pool, w.TaskQueue(), executeWorkflow, executeFnForScript)
	})
}
