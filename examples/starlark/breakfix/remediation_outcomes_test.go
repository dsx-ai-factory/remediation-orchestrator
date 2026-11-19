// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/bcmsim"
)

func TestExampleUnsafeEntrypointWaitsForActiveWork(t *testing.T) {
	f := newRemediationFixture(t, fixtureOptions{})
	job := f.startHeldWork(t)
	run := f.start(t, "example_entrypoint.star", "request_remediation", map[string]any{"hostname": exampleHost, "summary": exampleSummary})
	f.waitStates(t, "ALLOCATED", "DRAIN")
	f.syncSlurm(t)
	eventually(t, "drain check rejects the active allocation", func() (bool, error) {
		description, err := f.env.TemporalService.GetClient().DescribeWorkflowExecution(f.env.Context(), run.GetID(), run.GetRunID())
		if err != nil {
			return false, err
		}
		if description.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
			return false, fmt.Errorf("entrypoint closed before work completed")
		}
		for _, pending := range description.PendingActivities {
			message := pending.LastFailure.GetMessage()
			if pending.ActivityType.GetName() == "slurm/check_node_has_reached_state" && strings.Contains(message, exampleHost) && strings.Contains(message, "ALLOCATED") && strings.Contains(message, "DRAIN") {
				return true, nil
			}
		}
		return false, fmt.Errorf("no recorded unsuccessful drain check")
	})
	if request := f.request(t); request != nil {
		t.Fatalf("entrypoint published request before job completion: %v", request)
	}
	job.assertRunning(t)
	f.assertNoRepairOrResume(t, run)
	job.releaseAndWait(t)
	f.syncSlurm(t)
	f.await(t, run)
	assertRequestFields(t, f.request(t), map[string]any{"status": "pending"})
	f.assertDrained(t)
	f.assertNoRepairOrResume(t, run)
}

func TestExampleUnsafePollerRejectsActiveDrainedNode(t *testing.T) {
	f := newRemediationFixture(t, fixtureOptions{})
	job := f.startHeldWork(t)
	f.controller(t, "scontrol", "update", "NodeName="+exampleHost, "State=DRAIN", "Reason="+exampleDrainReason)
	f.syncSlurm(t)
	f.seedRequest(t, pendingRequest())
	run := f.start(t, "example_poller.star", "poll_remediation_requests", nil)
	f.await(t, run)
	assertRequestFields(t, f.request(t), map[string]any{"status": "needs_attention", "error": "node is not safely drained in Slurm"})
	history := f.history(t, run)
	for _, event := range history.Root.Events {
		if event.GetStartChildWorkflowExecutionInitiatedEventAttributes() != nil || event.GetChildWorkflowExecutionStartedEventAttributes() != nil {
			t.Fatal("rejected poller request launched a child workflow")
		}
	}
	f.assertNoRepairOrResume(t, run)
	f.assertDrained(t)
	job.assertRunning(t)
	job.releaseAndWait(t)
}

func TestExampleUnsafeDirectRemediationRejectsUndrainedNode(t *testing.T) {
	f := newRemediationFixture(t, fixtureOptions{})
	f.syncSlurm(t)
	f.assertCancellationPreservesRequest(t)
	f.seedRequest(t, pendingRequest())
	run := f.remediate(t)
	f.await(t, run)
	request := f.request(t)
	assertRequestFields(t, request, map[string]any{"status": "needs_attention"})
	assertAbsent(t, request, "agent_choice", "remediation_applied", "validated", "validated_slurm_states", "validated_bcm_status")
	f.waitStates(t, "IDLE")
	f.assertNoRepairOrResume(t, run)
}

func TestExampleRemediationRejectedPowerOn(t *testing.T) {
	f := newRemediationFixture(t, fixtureOptions{turns: repairTurns(false), rejectPowerOn: true})
	f.submit(t)
	run := f.remediate(t)
	f.await(t, run)
	request := f.request(t)
	assertRequestFields(t, request, map[string]any{"status": "needs_attention", "agent_choice": "ESCALATE", "agent_description": "BCM did not power on the node", "remediation_applied": false})
	assertAbsent(t, request, "last_action", "validated", "validated_slurm_states", "validated_bcm_status")
	f.assertPowerCalls(t, 1, http.StatusBadRequest)
	f.assertBCM(t, "DOWN")
	f.assertDrained(t)
	assertNoReturnToService(t, f.history(t, run))
}

func TestExampleRemediationFailedValidation(t *testing.T) {
	t.Run("decision_without_action", func(t *testing.T) {
		f := newRemediationFixture(t, fixtureOptions{turns: []llmTurn{{code: `choose("RETURN_TO_SERVICE", "Validate the node.")`}}})
		if err := f.bcm.UpdateNodeStatus(exampleHost, bcmsim.UpdateNodeStatusArgs{Status: "UP"}); err != nil {
			t.Fatal(err)
		}
		f.submit(t)
		run := f.remediate(t)
		f.await(t, run)
		f.assertValidationRejected(t, run, false)
		f.assertPowerCalls(t, 0, 0)
		f.assertBCM(t, "UP")
	})
	for _, failure := range []string{"bcm_down_after_successful_action", "slurm_allocated_after_successful_action"} {
		t.Run(failure, func(t *testing.T) {
			f, gate, run := startAtValidation(t, "slurm/get_node_by_key", false)
			var job *heldWork
			wantStates, wantBCM := []string{"IDLE", "DRAIN"}, "DOWN"
			if failure == "bcm_down_after_successful_action" {
				if err := f.bcm.UpdateNodeStatus(exampleHost, bcmsim.UpdateNodeStatusArgs{Status: "DOWN"}); err != nil {
					t.Fatal(err)
				}
			} else {
				f.controller(t, "scontrol", "update", "NodeName="+exampleHost, "State=UNDRAIN")
				f.waitStates(t, "IDLE")
				job = f.startHeldWork(t)
				f.controller(t, "scontrol", "update", "NodeName="+exampleHost, "State=DRAIN", "Reason="+exampleDrainReason)
				f.syncSlurm(t)
				wantStates, wantBCM = []string{"ALLOCATED", "DRAIN"}, "UP"
			}
			gate.release()
			f.await(t, run)
			f.assertValidationRejected(t, run, true)
			assertValidationObservation(t, f.history(t, run), gate.activityID, wantStates, wantBCM)
			f.assertBCM(t, wantBCM)
			f.assertPowerCalls(t, 1, http.StatusOK)
			if job != nil {
				job.assertRunning(t)
				job.releaseAndWait(t)
			}
		})
	}
}

func pendingRequest() map[string]any {
	return map[string]any{"hostname": exampleHost, "summary": exampleSummary, "status": "pending"}
}

func assertRequestFields(t *testing.T, request, fields map[string]any) {
	t.Helper()
	for key, want := range fields {
		if request[key] != want {
			t.Errorf("request[%q] = %v, want %v; request=%v", key, request[key], want, request)
		}
	}
}

func assertAbsent(t *testing.T, request map[string]any, keys ...string) {
	t.Helper()
	for _, key := range keys {
		if value, present := request[key]; present {
			t.Errorf("unexpected request[%q]=%v", key, value)
		}
	}
}

func (f *remediationFixture) assertResolved(t *testing.T) {
	t.Helper()
	request := f.request(t)
	assertRequestFields(t, request, map[string]any{"status": "resolved", "agent_choice": "RETURN_TO_SERVICE", "remediation_applied": true, "validated": true, "validated_bcm_status": "UP"})
	states, ok := valueStates(request["validated_slurm_states"])
	if !ok {
		t.Fatalf("validation states missing or malformed: %v", request)
	}
	if !sameStates(states, []string{"IDLE", "DRAIN"}) {
		t.Errorf("validated states = %v", states)
	}
	f.assertBCM(t, "UP")
	f.waitStates(t, "IDLE")
}

func (f *remediationFixture) assertPowerCalls(t *testing.T, count, status int) {
	t.Helper()
	calls := f.bcm.powerCalls()
	if len(calls) != count {
		t.Fatalf("power calls = %v, want %d", calls, count)
	}
	for _, call := range calls {
		if call.Status != status || !strings.EqualFold(call.Operation, "ON") || !slices.Equal(call.Devices, []string{f.bcm.target}) {
			t.Errorf("unexpected power operation: %+v", call)
		}
	}
}

func (f *remediationFixture) assertNoRepairOrResume(t *testing.T, run client.WorkflowRun) {
	t.Helper()
	f.assertPowerCalls(t, 0, 0)
	f.assertBCM(t, "DOWN")
	if count := f.llm.callCount(); count != 0 {
		t.Errorf("unsafe request invoked LLM %d times", count)
	}
	history := f.history(t, run)
	assertNoReturnToService(t, history)
	if len(history.Descendants) != 0 {
		t.Errorf("unsafe request launched %d child workflows", len(history.Descendants))
	}
}

func (f *remediationFixture) assertValidationRejected(t *testing.T, run client.WorkflowRun, applied bool) {
	t.Helper()
	request := f.request(t)
	assertRequestFields(t, request, map[string]any{"status": "needs_attention", "agent_choice": "RETURN_TO_SERVICE", "remediation_applied": applied})
	assertAbsent(t, request, "validated", "validated_slurm_states", "validated_bcm_status")
	f.assertDrained(t)
	history := f.history(t, run)
	assertNoReturnToService(t, history)
}
