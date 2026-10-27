// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// resolveIn runs ResolveRunningScope inside a workflow whose context carries
// storage, recording script and workflowName into it when record is set
func resolveIn(t *testing.T, withStorage, record bool, script, workflowName string) (ResolvedScope, error) {
	t.Helper()
	var resolved ResolvedScope
	var resolveErr error
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if withStorage {
			tls := scriptrt.NewThreadLocalStorage("", "")
			if record {
				tls.SetRunningWorkflow(script, workflowName)
			}
			ctx = scriptrt.WithThreadLocalStorageInContext(ctx, tls)
		}
		resolved, resolveErr = ResolveRunningScope(ctx)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	return resolved, resolveErr
}

func TestResolveRunningScopeReadsTheRunningWorkflow(t *testing.T) {
	for _, want := range []PipelineScope{TouchlessPipelineScope(), TouchlessPipelineSpecScope()} {
		resolved, err := resolveIn(t, true, true, want.ScriptName, want.EntrypointName)
		if err != nil {
			t.Fatalf("ResolveRunningScope: %v", err)
		}
		if resolved.Scope() != want || resolved.DryRunOnly() {
			t.Errorf("resolved = %+v dry-run-only %v, want %+v able to act", resolved.Scope(), resolved.DryRunOnly(), want)
		}
	}
}

// a dry run previews the real pipeline, so it reads that pipeline's own
// scope, marked so no tick from it can act
func TestResolveRunningScopeLendsADryRunEntrypointItsPipelinesScope(t *testing.T) {
	resolved, err := resolveIn(t, true, true, TouchlessPipelineScriptName, TouchlessPipelineSpecDryRunEntrypointName)
	if err != nil {
		t.Fatalf("ResolveRunningScope: %v", err)
	}
	if resolved.Scope() != TouchlessPipelineSpecScope() || !resolved.DryRunOnly() {
		t.Errorf("resolved = %+v dry-run-only %v, want the spec pipeline's scope, dry-run only", resolved.Scope(), resolved.DryRunOnly())
	}
}

// the run-selection tags a scope carries come from its catalog entry, for a
// dry-run entrypoint as for the live one
func TestResolvedScopeCarriesItsCatalogEntrysTags(t *testing.T) {
	for _, entry := range RegisteredPipelines() {
		entrypoints := append([]string{entry.Scope.EntrypointName}, entry.DryRunEntrypoints...)
		for _, entrypoint := range entrypoints {
			resolved, err := resolveIn(t, true, true, entry.Scope.ScriptName, entrypoint)
			if err != nil {
				t.Fatalf("%s: ResolveRunningScope: %v", entrypoint, err)
			}
			if !slices.Equal(resolved.RunSelectionTags(), entry.RunSelectionTags) {
				t.Errorf("%s: tags = %v, want the catalog's %v", entrypoint, resolved.RunSelectionTags(), entry.RunSelectionTags)
			}
		}
	}
}

// an undeclared dry-run name, or a declared one under another script, is
// just another unregistered workflow
func TestResolveRunningScopeRefusesAnUnregisteredWorkflow(t *testing.T) {
	for _, running := range []PipelineScope{
		{ScriptName: TouchlessPipelineScriptName, EntrypointName: "tick_entry"},
		{ScriptName: TouchlessPipelineScriptName, EntrypointName: "pipeline_main_dry_run"},
		{ScriptName: "other.star", EntrypointName: TouchlessPipelineSpecDryRunEntrypointName},
	} {
		_, err := resolveIn(t, true, true, running.ScriptName, running.EntrypointName)
		if err == nil || !strings.Contains(err.Error(), "unregistered pipeline scope") {
			t.Errorf("%s/%s: error = %v, want the unregistered running workflow refused", running.ScriptName, running.EntrypointName, err)
		}
	}
}

// the REPL and an agent create storage but record no running workflow, and
// a bare workflow carries no storage at all. Both shapes are refused by name
func TestResolveRunningScopeRefusesAContextRunningNoScriptWorkflow(t *testing.T) {
	for name, withStorage := range map[string]bool{"storage without a running workflow": true, "no storage": false} {
		t.Run(name, func(t *testing.T) {
			if _, err := resolveIn(t, withStorage, false, "", ""); !errors.Is(err, ErrNoRunningWorkflow) {
				t.Errorf("error = %v, want ErrNoRunningWorkflow", err)
			}
		})
	}
}
