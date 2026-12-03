// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptworkflow_test

import (
	"context"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"

	// builtins looks up its optional slurm dependency by name, which fails
	// unless slurm is linked, so the test links every public module.
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
)

// Both on_failure handlers can complete on a canceled context, so running
// either one after cancellation completes the workflow instead of canceling it.
const cancelSkipsFailureScript = `
def wait():
    '''Wait to be canceled.'''
    sleep("1h")

def fail_now():
    '''Fail before cancellation.'''
    fail("expected failure")

def swallow():
    '''Turn the cancellation into a plain failure.'''
    result = sleep("1h", maestro = {"use_result": True})
    fail("sleep returned %s" % result)

def ignore(error=None, errors=None):
    '''Return without calling a module.

    Args:
        error: string, most recent error.
        errors: list[string], error history.
    '''
    return

def retry(error=None, errors=None):
    '''Wait on the first attempt, and return on any retry.

    Args:
        error: string, most recent error.
        errors: list[string], error history.
    '''
    if len(errors) > 1:
        return
    sleep("1h")

register_workflow(wait, on_failure = ignore)
register_workflow(fail_now, on_failure = retry)
register_workflow(swallow, on_failure = ignore)
`

func TestCancelSkipsOnFailureWithoutOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	env, err := testenv.New(ctx, slogt.New(t), testenv.Config{
		TestName: t.Name(),
		MockDB:   true,
		Scripts:  map[string]string{"cancel_skips_failure.star": cancelSkipsFailureScript},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := env.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	tc := env.TemporalService.GetClient()

	for _, test := range []struct {
		name     string
		function string
	}{
		{name: "canceled before on_failure", function: "wait"},
		{name: "canceled during on_failure", function: "fail_now"},
		{name: "cancellation turned into a failure", function: "swallow"},
	} {
		t.Run(test.name, func(t *testing.T) {
			run, err := env.StartWorkflow("cancel_skips_failure.star", test.function, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := temporaltest.WaitForTimerStarted(env.Context(), tc, run); err != nil {
				t.Fatal(err)
			}
			if err := tc.CancelWorkflow(env.Context(), run.GetID(), run.GetRunID()); err != nil {
				t.Fatal(err)
			}
			if err := run.Get(env.Context(), nil); !temporal.IsCanceledError(err) {
				t.Fatalf("workflow error = %v, want canceled", err)
			}
		})
	}
}
