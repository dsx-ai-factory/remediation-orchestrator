// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// recordedApprovalRun runs awaitRecordedApproval inside a workflow of its own,
// with the approval state exposed through the same query the agent workflow
// uses, and returns what the wait reported. vote, when set, is sent one second
// in for the pending proposal's call ID (or for callID when given).
func recordedApprovalRun(t *testing.T, timeout time.Duration, vote *ApprovalDecision, callID string) (approvalOutcome, ApprovalState) {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	mod := &Module{}
	var after ApprovalState
	wf := func(ctx workflow.Context) (approvalOutcome, error) {
		state := &ApprovalState{ProtocolVersion: 1}
		if err := workflow.SetQueryHandler(ctx, approvalStateQueryName, func() (ApprovalState, error) { return *state, nil }); err != nil {
			return approvalOutcome{}, err
		}
		waiting := false
		outcome, err := mod.awaitRecordedApproval(ctx, state, ApprovalRequest{ToolName: "act", Code: "act()", Iteration: 3}, time.Time{}, timeout, &waiting, false, "wf", "run", nil, notifyEvent{})
		after = *state
		if waiting {
			t.Error("the waiting flag must be cleared when the wait ends")
		}
		return outcome, err
	}
	env.RegisterWorkflow(wf)
	if vote != nil {
		env.RegisterDelayedCallback(func() {
			value, err := env.QueryWorkflow(approvalStateQueryName)
			if err != nil {
				t.Fatal(err)
			}
			var state ApprovalState
			if err := value.Get(&state); err != nil || state.Pending == nil {
				t.Fatalf("no pending proposal to vote on: %+v, %v", state, err)
			}
			sent := *vote
			sent.CallID = state.Pending.CallID
			if callID != "" {
				sent.CallID = callID
			}
			env.SignalWorkflow(approveCallSignalName, sent)
		}, time.Second)
	}
	env.ExecuteWorkflow(wf)
	if !env.IsWorkflowCompleted() {
		t.Fatal("the workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var outcome approvalOutcome
	if err := env.GetWorkflowResult(&outcome); err != nil {
		t.Fatal(err)
	}
	return outcome, after
}

// The call ID binds a decision to its proposal; this layer keeps what a record
// needs beside it: the hash of the code decided on, who decided, when, and the
// expiry the wait ran under.
func TestRecordedApprovalKeepsApproverHashAndTime(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	outcome, after := recordedApprovalRun(t, 30*time.Minute, &ApprovalDecision{Decision: "approve", Approver: "jdoe", ApprovedAt: at}, "")
	if outcome.Result != approvalResultApproved || outcome.Approver != "jdoe" || !outcome.ApprovedAt.Equal(at) {
		t.Errorf("outcome = %+v, want approved by jdoe at %s", outcome, at)
	}
	if outcome.CodeHash != codeHash("act()") || outcome.ExpiresAt.IsZero() {
		t.Errorf("outcome = %+v, want the code's hash and an expiry", outcome)
	}
	if after.Pending != nil {
		t.Errorf("the proposal must not stay pending after the decision: %+v", after.Pending)
	}

	outcome, _ = recordedApprovalRun(t, 0, &ApprovalDecision{Decision: "approve"}, "")
	if outcome.Result != approvalResultApproved || outcome.ApprovedAt.IsZero() || !outcome.ExpiresAt.IsZero() {
		t.Errorf("a vote without a time is recorded at the workflow's clock, and no timeout means no expiry: %+v", outcome)
	}
}

func TestRecordedApprovalDenialNamesTheApprover(t *testing.T) {
	outcome, _ := recordedApprovalRun(t, 30*time.Minute, &ApprovalDecision{Decision: "deny", Approver: "jdoe"}, "")
	if outcome.Result != approvalResultDenied || outcome.Approver != "jdoe" || outcome.granted() {
		t.Errorf("outcome = %+v, want a denial by jdoe", outcome)
	}
}

// With no valid vote inside the timeout the wait expires; a vote for another
// call ID does not count and does not extend it.
func TestRecordedApprovalExpires(t *testing.T) {
	for _, vote := range []*ApprovalDecision{nil, {Decision: "approve", Approver: "jdoe"}} {
		outcome, after := recordedApprovalRun(t, 2*time.Minute, vote, "another-call")
		if outcome.Result != approvalResultExpired || outcome.granted() || outcome.Approver != "" {
			t.Errorf("outcome = %+v, want an expiry with no approver", outcome)
		}
		if outcome.Reason == "" || after.Pending != nil {
			t.Errorf("an expiry says why and leaves nothing pending: %+v, %+v", outcome, after.Pending)
		}
	}
}
