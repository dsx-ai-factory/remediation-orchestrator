// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// ErrNoRunningWorkflow refuses a scope resolution from a context that runs
// no script workflow, such as the REPL's: there is no pipeline to name
var ErrNoRunningWorkflow = errors.New("pipeline scope: this context runs no script workflow")

// ResolvedScope is the pipeline a tick runs as. Its fields are unexported,
// so only ResolveRunningScope yields one naming a pipeline; the zero value
// names none, and the store refuses its empty pair
type ResolvedScope struct {
	scope    PipelineScope
	scriptID uuid.UUID
	tag      string
}

// RunSelectionTag is the one tag the runs this pipeline launches carry and
// its reads select by
func (r ResolvedScope) RunSelectionTag() string {
	return r.tag
}

// Scope is the plain pair for activity arguments: the data converter drops
// unexported fields, so a ResolvedScope cannot cross into an activity
func (r ResolvedScope) Scope() PipelineScope {
	return r.scope
}

// ScriptID is the script version the tick runs, which the pipeline's specs
// are recorded under
func (r ResolvedScope) ScriptID() uuid.UUID {
	return r.scriptID
}

// ResolveRunningScope is the pipeline whose workflow this context executes,
// so a script cannot name another pipeline's pair. specTag is the spec's
// optional run_selection_tag, empty when undeclared
func ResolveRunningScope(ctx workflow.Context, specTag string) (ResolvedScope, error) {
	tls, ok := scriptrt.GetThreadLocalStorageFromContext(ctx)
	if !ok {
		return ResolvedScope{}, ErrNoRunningWorkflow
	}
	running, ok := tls.RunningWorkflow()
	if !ok {
		return ResolvedScope{}, ErrNoRunningWorkflow
	}
	scope := PipelineScope{ScriptName: running.ScriptName, EntrypointName: running.Workflow}
	tag, err := runSelectionTag(scope, specTag)
	if err != nil {
		return ResolvedScope{}, fmt.Errorf("pipeline scope: %w", err)
	}
	return ResolvedScope{scope: scope, scriptID: running.ScriptID, tag: tag}, nil
}

// runSelectionTag holds a spec's tag to the catalog's while views still
// select a pipeline's runs by the catalog entry: a mismatch would hide every
// run the pipeline launches from its own pages
func runSelectionTag(scope PipelineScope, specTag string) (string, error) {
	for _, entry := range RegisteredPipelines() {
		if entry.Scope != scope {
			continue
		}
		if len(entry.RunSelectionTags) != 1 {
			return "", fmt.Errorf("catalog entry %s/%s selects its runs by %v; a pipeline has exactly one tag",
				scope.ScriptName, scope.EntrypointName, entry.RunSelectionTags)
		}
		catalogTag := entry.RunSelectionTags[0]
		if specTag != "" && specTag != catalogTag {
			return "", fmt.Errorf("spec run_selection_tag %q differs from %q, the tag pipeline %s/%s's pages select its runs by; make them equal",
				specTag, catalogTag, scope.ScriptName, scope.EntrypointName)
		}
		// TODO: remove the catalog fallback once every deployed spec declares
		// run_selection_tag, and make the field required
		return catalogTag, nil
	}
	if specTag == "" {
		return "", validateRegisteredPipelineScope(scope)
	}
	return specTag, nil
}
