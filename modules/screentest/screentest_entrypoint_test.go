// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestValidateStatusEntrypointExistsUsesExistenceLookup(t *testing.T) {
	t.Parallel()

	exactLookupCalls := 0
	var gotEntrypointType scriptrt.EntrypointType
	var gotScriptName, gotEntrypointName string
	module := &Module{wfOps: WorkflowOps{
		HasEntrypointFn: func(_ workflow.Context, entrypointType scriptrt.EntrypointType, scriptName, entrypointName string) (bool, error) {
			exactLookupCalls++
			gotEntrypointType = entrypointType
			gotScriptName = scriptName
			gotEntrypointName = entrypointName
			return true, nil
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return module.validateStatusEntrypointExists(ctx, "screen_test_phase", "test.star")
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if exactLookupCalls != 1 {
		t.Fatalf("HasEntrypoint() calls = %d, want 1", exactLookupCalls)
	}
	if gotEntrypointType != ScreenTestEntrypoint || gotScriptName != "test.star" || gotEntrypointName != "screen_test_phase" {
		t.Fatalf("HasEntrypoint() args = (%q, %q, %q)", gotEntrypointType, gotScriptName, gotEntrypointName)
	}
}

func TestValidateStatusEntrypointExistsRejectsMissingEntrypoint(t *testing.T) {
	t.Parallel()

	module := &Module{wfOps: WorkflowOps{
		HasEntrypointFn: func(workflow.Context, scriptrt.EntrypointType, string, string) (bool, error) {
			return false, nil
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return module.validateStatusEntrypointExists(ctx, "missing_entrypoint", "missing.star")
	})
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("workflow error = nil, want missing validation workflow error")
	}
}

func TestValidateStatusEntrypointExistsPropagatesLookupError(t *testing.T) {
	t.Parallel()

	module := &Module{wfOps: WorkflowOps{
		HasEntrypointFn: func(workflow.Context, scriptrt.EntrypointType, string, string) (bool, error) {
			return false, errors.New("lookup failed")
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return module.validateStatusEntrypointExists(ctx, "screen_test_phase", "test.star")
	})
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("workflow error = nil, want lookup error")
	}
}

func TestValidateStartScreenTestEntrypointUsesExistenceLookup(t *testing.T) {
	t.Parallel()

	lookupCalls := 0
	fullLookupCalls := 0
	var gotEntrypointType scriptrt.EntrypointType
	var gotScriptName, gotEntrypointName string
	module := &Module{wfOps: WorkflowOps{
		HasEntrypointFn: func(_ workflow.Context, entrypointType scriptrt.EntrypointType, scriptName, entrypointName string) (bool, error) {
			lookupCalls++
			gotEntrypointType = entrypointType
			gotScriptName = scriptName
			gotEntrypointName = entrypointName
			return true, nil
		},
		GetEntrypointsFn: func(workflow.Context, scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
			fullLookupCalls++
			return nil, nil
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return module.validateStartScreenTestEntrypoint(ctx, 2, "screen_test_phase", "test.star")
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if lookupCalls != 1 {
		t.Fatalf("HasEntrypoint() calls = %d, want 1", lookupCalls)
	}
	if fullLookupCalls != 0 {
		t.Fatalf("GetEntrypoints() calls = %d, want 0", fullLookupCalls)
	}
	if gotEntrypointType != ScreenTestEntrypoint || gotScriptName != "test.star" || gotEntrypointName != "screen_test_phase" {
		t.Fatalf("HasEntrypoint() args = (%q, %q, %q)", gotEntrypointType, gotScriptName, gotEntrypointName)
	}
}

// TestGetValidationEntrypointUsesScopedLookupWhenScriptIDNil guards the
// production defect where the nil-script-id path fetched every entrypoint of
// the type in the tenant's store, which exceeded Temporal's activity result
// size limit on large stores and never launched the e2e pipeline. Without a
// script ID, getValidationEntrypoint must call the scoped GetEntrypoint, not
// the type-wide GetEntrypoints.
func TestGetValidationEntrypointUsesScopedLookupWhenScriptIDNil(t *testing.T) {
	t.Parallel()

	scopedCalls := 0
	unscopedCalls := 0
	want := scriptrt.NewTestEntrypoint("screen_snst_phase", scriptrt.EntrypointTypeSchedule, uuid.New(), "screen.star")
	module := &Module{wfOps: WorkflowOps{
		GetEntrypointFn: func(_ workflow.Context, et scriptrt.EntrypointType, scriptName, entrypointName string) (*scriptrt.Entrypoint, error) {
			scopedCalls++
			if et != ScreenTestEntrypoint || scriptName != "screen.star" || entrypointName != "screen_snst_phase" {
				t.Errorf("GetEntrypoint() args = (%q, %q, %q)", et, scriptName, entrypointName)
			}
			return want, nil
		},
		GetEntrypointsFn: func(workflow.Context, scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
			unscopedCalls++
			return nil, errors.New("GetEntrypoints must not be used for the nil-script-id path")
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	var got *scriptrt.Entrypoint
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		got, err = module.getValidationEntrypoint(ctx, "screen_snst_phase", "screen.star", nil)
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if scopedCalls != 1 {
		t.Fatalf("GetEntrypoint() calls = %d, want 1", scopedCalls)
	}
	if unscopedCalls != 0 {
		t.Fatalf("GetEntrypoints() calls = %d, want 0", unscopedCalls)
	}
	if got != want {
		t.Fatalf("getValidationEntrypoint() = %v, want %v", got, want)
	}
}

func TestValidateStartScreenTestEntrypointReplaysLegacyLookup(t *testing.T) {
	t.Parallel()

	legacyLookupCalls := 0
	existenceLookupCalls := 0
	module := &Module{wfOps: WorkflowOps{
		HasEntrypointFn: func(workflow.Context, scriptrt.EntrypointType, string, string) (bool, error) {
			existenceLookupCalls++
			return false, nil
		},
		GetEntrypointFn: func(_ workflow.Context, entrypointType scriptrt.EntrypointType, scriptName, entrypointName string) (*scriptrt.Entrypoint, error) {
			legacyLookupCalls++
			if entrypointType != ScreenTestEntrypoint || scriptName != "test.star" || entrypointName != "screen_test_phase" {
				t.Errorf("GetEntrypoint() args = (%q, %q, %q)", entrypointType, scriptName, entrypointName)
			}
			return nil, errors.New("legacy lookup")
		},
	}}

	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return module.validateStartScreenTestEntrypoint(ctx, 1, "screen_test_phase", "test.star")
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "validation workflow not found: screen_test_phase: legacy lookup") {
		t.Fatalf("workflow error = %v, want legacy lookup error", err)
	}
	if legacyLookupCalls != 1 {
		t.Fatalf("GetEntrypoint() calls = %d, want 1", legacyLookupCalls)
	}
	if existenceLookupCalls != 0 {
		t.Fatalf("HasEntrypoint() calls = %d, want 0", existenceLookupCalls)
	}
}
