// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"errors"
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// ErrNoRunningWorkflow refuses a scope resolution from a context that runs
// no script workflow, such as the REPL's: there is no pipeline to name
var ErrNoRunningWorkflow = errors.New("pipeline scope: this context runs no script workflow")

// ErrDryRunOnlyScope refuses a live tick from a dry-run entrypoint: it runs
// under its pipeline's own identity, so acting would be the pipeline acting
var ErrDryRunOnlyScope = errors.New("pipeline scope: a dry-run entrypoint ticks only with dry_run=True")

// ResolvedScope is a scope checked against the catalog. Its fields are
// unexported, so only ResolveRunningScope yields one naming a pipeline; the
// zero value names none, and the store refuses its empty pair
type ResolvedScope struct {
	scope      PipelineScope
	tags       []string
	dryRunOnly bool
}

// RunSelectionTags are the catalog entry's tags: the runs this pipeline
// launches carry them and its reads select by them
func (r ResolvedScope) RunSelectionTags() []string {
	return slices.Clone(r.tags)
}

// Scope is the plain pair for activity arguments: the data converter drops
// unexported fields, so a ResolvedScope cannot cross into an activity
func (r ResolvedScope) Scope() PipelineScope {
	return r.scope
}

// DryRunOnly reports a scope lent to a dry-run entrypoint
func (r ResolvedScope) DryRunOnly() bool {
	return r.dryRunOnly
}

// ResolveRunningScope is the registered pipeline whose workflow this context
// executes, so a script cannot name another pipeline's pair
func ResolveRunningScope(ctx workflow.Context) (ResolvedScope, error) {
	tls, ok := scriptrt.GetThreadLocalStorageFromContext(ctx)
	if !ok {
		return ResolvedScope{}, ErrNoRunningWorkflow
	}
	script, workflowName, ok := tls.RunningWorkflow()
	if !ok {
		return ResolvedScope{}, ErrNoRunningWorkflow
	}
	scope := PipelineScope{ScriptName: script, EntrypointName: workflowName}
	for _, entry := range RegisteredPipelines() {
		if entry.Scope == scope {
			return ResolvedScope{scope: scope, tags: entry.RunSelectionTags}, nil
		}
		if entry.Scope.ScriptName == script && slices.Contains(entry.DryRunEntrypoints, workflowName) {
			return ResolvedScope{scope: entry.Scope, tags: entry.RunSelectionTags, dryRunOnly: true}, nil
		}
	}
	return ResolvedScope{}, fmt.Errorf("pipeline scope: %w", validateRegisteredPipelineScope(scope))
}
