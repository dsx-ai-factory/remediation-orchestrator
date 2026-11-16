// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

var testScriptID = uuid.MustParse("00000000-0000-0000-0000-0000000000a1")

// resolveIn runs ResolveRunningScope inside a workflow whose context carries
// storage, recording script and workflowName into it when record is set
func resolveIn(t *testing.T, withStorage, record bool, script, workflowName, specTag string) (ResolvedScope, error) {
	t.Helper()
	var resolved ResolvedScope
	var resolveErr error
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if withStorage {
			tls := scriptrt.NewThreadLocalStorage("", "")
			if record {
				tls.SetRunningWorkflow(scriptrt.RunningWorkflow{ScriptID: testScriptID, ScriptName: script, Workflow: workflowName})
			}
			ctx = scriptrt.WithThreadLocalStorageInContext(ctx, tls)
		}
		resolved, resolveErr = ResolveRunningScope(ctx, specTag)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	return resolved, resolveErr
}

func TestResolveRunningScopeReadsTheRunningWorkflow(t *testing.T) {
	t.Parallel()
	for _, want := range []PipelineScope{TouchlessPipelineScope(), TouchlessPipelineSpecScope()} {
		resolved, err := resolveIn(t, true, true, want.ScriptName, want.EntrypointName, "")
		if err != nil {
			t.Fatalf("ResolveRunningScope: %v", err)
		}
		if resolved.Scope() != want || resolved.ScriptID() != testScriptID {
			t.Errorf("resolved = %+v script %s, want %+v script %s", resolved.Scope(), resolved.ScriptID(), want, testScriptID)
		}
	}
}

// a spec without run_selection_tag takes its catalog entry's one tag
func TestResolvedScopeFallsBackToTheCatalogsTag(t *testing.T) {
	t.Parallel()
	for _, entry := range RegisteredPipelines() {
		resolved, err := resolveIn(t, true, true, entry.Scope.ScriptName, entry.Scope.EntrypointName, "")
		if err != nil {
			t.Fatalf("%s: ResolveRunningScope: %v", entry.ID, err)
		}
		if want := entry.RunSelectionTags; len(want) != 1 || resolved.RunSelectionTag() != want[0] {
			t.Errorf("%s: tag = %q, want the catalog's one tag of %v", entry.ID, resolved.RunSelectionTag(), want)
		}
	}
}

func TestResolvedScopeTakesTheSpecsTag(t *testing.T) {
	t.Parallel()
	t.Run("cataloged pipeline, the catalog's tag", func(t *testing.T) {
		t.Parallel()
		live := TouchlessPipelineScope()
		resolved, err := resolveIn(t, true, true, live.ScriptName, live.EntrypointName, E2ETouchlessPipelineTag)
		if err != nil {
			t.Fatalf("ResolveRunningScope: %v", err)
		}
		if resolved.RunSelectionTag() != E2ETouchlessPipelineTag {
			t.Errorf("tag = %q, want the spec's %q", resolved.RunSelectionTag(), E2ETouchlessPipelineTag)
		}
	})
	t.Run("uncataloged pipeline", func(t *testing.T) {
		t.Parallel()
		resolved, err := resolveIn(t, true, true, "new.star", "run", "new_pipeline")
		if err != nil {
			t.Fatalf("ResolveRunningScope: %v", err)
		}
		if resolved.Scope() != (PipelineScope{ScriptName: "new.star", EntrypointName: "run"}) || resolved.RunSelectionTag() != "new_pipeline" {
			t.Errorf("resolved = %+v tag %q, want new.star/run tagged new_pipeline", resolved.Scope(), resolved.RunSelectionTag())
		}
	})
}

// views still select a cataloged pipeline's runs by the catalog's tag, so a
// spec tagging them otherwise would hide every run it launches
func TestResolveRunningScopeRefusesASpecTagThatDiffersFromTheCatalogs(t *testing.T) {
	t.Parallel()
	live := TouchlessPipelineScope()
	_, err := resolveIn(t, true, true, live.ScriptName, live.EntrypointName, E2ETouchlessSpecPipelineTag)
	if err == nil || !strings.Contains(err.Error(), "spec run_selection_tag") || !strings.Contains(err.Error(), "make them equal") ||
		!strings.Contains(err.Error(), E2ETouchlessSpecPipelineTag) || !strings.Contains(err.Error(), E2ETouchlessPipelineTag) {
		t.Errorf("error = %v, want the mismatch refused naming both tags", err)
	}
}

// with neither the spec's tag nor a catalog entry there is nothing to
// select the pipeline's runs by
func TestResolveRunningScopeRefusesAnUntaggedUnregisteredWorkflow(t *testing.T) {
	t.Parallel()
	for _, running := range []PipelineScope{
		{ScriptName: TouchlessPipelineScriptName, EntrypointName: "tick_entry"},
		{ScriptName: "other.star", EntrypointName: TouchlessPipelineEntrypointName},
	} {
		_, err := resolveIn(t, true, true, running.ScriptName, running.EntrypointName, "")
		if err == nil || !strings.Contains(err.Error(), "unregistered pipeline scope") {
			t.Errorf("%s/%s: error = %v, want the unregistered running workflow refused", running.ScriptName, running.EntrypointName, err)
		}
	}
}

// the REPL and an agent create storage but record no running workflow, and
// a bare workflow carries no storage at all. Both shapes are refused by name
func TestResolveRunningScopeRefusesAContextRunningNoScriptWorkflow(t *testing.T) {
	t.Parallel()
	for name, withStorage := range map[string]bool{"storage without a running workflow": true, "no storage": false} {
		name, withStorage := name, withStorage
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := resolveIn(t, withStorage, false, "", "", ""); !errors.Is(err, ErrNoRunningWorkflow) {
				t.Errorf("error = %v, want ErrNoRunningWorkflow", err)
			}
		})
	}
}
