// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package replserver

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// RuntimeBuilder constructs a per-tenant *scriptrt.Runtime from a TOML config
// string. Called from within the REPL workflow when a non-default tenant
// session starts.
type RuntimeBuilder func(configTOML string) (*scriptrt.Runtime, error)

// REPLRunner holds dependencies needed to run REPL workflows.
// Follows the same pattern as scriptworkflow.WorkflowRunner.
type REPLRunner struct {
	Runtime *scriptrt.Runtime
	Worker  worker.Worker

	// AnalysisFunctionHook and AnalysisFunctionReturnHook, when non-nil, are injected
	// into every cell execution thread. During replay they capture function call/return
	// events into the shared AnalysisLog, giving the REPL cell timeline the same
	// function-level rows the main script timeline gets via GetScriptWorkflowDefinition.
	// In production these are nil and have no effect.
	AnalysisFunctionHook       scriptrt.FunctionHook
	AnalysisFunctionReturnHook scriptrt.FunctionReturnHook

	runtimeBuilder              RuntimeBuilder
	resolveTransitiveLoadDepsFn temporalutil.ExecuteActivityFunc[resolveTransitiveLoadDepsArgs, resolveTransitiveLoadDepsResult]
	insertREPLSessionFn         temporalutil.ExecuteActivityFunc[insertREPLSessionArgs, insertREPLSessionResult]
	updateREPLSessionStatusFn   temporalutil.ExecuteActivityFunc[updateREPLSessionStatusArgs, updateREPLSessionStatusResult]
}

// NewREPLRunner creates and initializes a new REPLRunner.
// runtimeBuilder is optional; when provided, non-default-tenant sessions get a
// per-tenant runtime instead of the global one.
func NewREPLRunner(rt *scriptrt.Runtime, w worker.Worker, st store.Store, rb RuntimeBuilder) *REPLRunner {
	ra := &replActivities{store: st}

	return &REPLRunner{
		Runtime:        rt,
		Worker:         w,
		runtimeBuilder: rb,
		resolveTransitiveLoadDepsFn: temporalutil.RegisterActivity(
			w, "replserver", "resolve_transitive_load_deps",
			ra.resolveTransitiveLoadDeps, temporalutil.DefaultFastTimeout),
		insertREPLSessionFn: temporalutil.RegisterActivity(
			w, "replserver", "insert_repl_session",
			ra.insertREPLSession, temporalutil.DefaultFastTimeout),
		updateREPLSessionStatusFn: temporalutil.RegisterActivity(
			w, "replserver", "update_repl_session_status",
			ra.updateREPLSessionStatus, temporalutil.DefaultFastTimeout),
	}
}
