// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
)

type exampleRunHistory struct {
	WorkflowID, RunID string
	Events            []*historypb.HistoryEvent
}
type exampleHistory struct {
	Root        exampleRunHistory
	Descendants []exampleRunHistory
	TargetUUID  string
}
type recordedActivity struct {
	scheduled *historypb.HistoryEvent
	completed *historypb.HistoryEvent
}

func (a recordedActivity) name() string {
	return a.scheduled.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName()
}

func (a recordedActivity) input(value any) error {
	return decodeHistory(a.scheduled.GetActivityTaskScheduledEventAttributes().GetInput(), value)
}

func (a recordedActivity) result(value any) error {
	if a.completed == nil {
		return fmt.Errorf("%s activity %d has no successful completion", a.name(), a.scheduled.EventId)
	}
	return decodeHistory(a.completed.GetActivityTaskCompletedEventAttributes().GetResult(), value)
}

func decodeHistory(payloads *commonpb.Payloads, value any) error {
	if len(payloads.GetPayloads()) != 1 {
		return fmt.Errorf("expected one history payload, got %d", len(payloads.GetPayloads()))
	}
	return temporalcodec.NewHistoryDataConverter().FromPayloads(payloads, value)
}
func runKey(run exampleRunHistory) string { return run.WorkflowID + "/" + run.RunID }
func executionKey(execution *commonpb.WorkflowExecution) string {
	return execution.GetWorkflowId() + "/" + execution.GetRunId()
}

func (f *remediationFixture) history(t *testing.T, run client.WorkflowRun) exampleHistory {
	t.Helper()
	h := exampleHistory{TargetUUID: f.bcm.target}
	seen := map[string]bool{}
	var read func(string, string) exampleRunHistory
	read = func(id, runID string) exampleRunHistory {
		if id == "" || runID == "" {
			t.Fatal("history requires exact workflow and run IDs")
		}
		result := exampleRunHistory{WorkflowID: id, RunID: runID}
		if seen[runKey(result)] {
			t.Fatalf("duplicate child execution %s", runKey(result))
		}
		seen[runKey(result)] = true
		// The iterator fetches every page; a partial history cannot prove absence.
		iterator := f.env.TemporalService.GetClient().GetWorkflowHistory(f.env.Context(), id, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
		for iterator.HasNext() {
			event, err := iterator.Next()
			if err != nil {
				t.Fatalf("read exact history %s: %v", runKey(result), err)
			}
			result.Events = append(result.Events, event)
		}
		for _, event := range result.Events {
			if child := event.GetChildWorkflowExecutionStartedEventAttributes(); child != nil {
				execution := child.GetWorkflowExecution()
				descendant := read(execution.GetWorkflowId(), execution.GetRunId())
				h.Descendants = append(h.Descendants, descendant)
			}
		}
		return result
	}
	h.Root = read(run.GetID(), run.GetRunID())
	if err := checkHistoryCoverage(h); err != nil {
		t.Fatal(err)
	}
	return h
}

func checkHistoryCoverage(h exampleHistory) error {
	runs := append([]exampleRunHistory{h.Root}, h.Descendants...)
	indexed := map[string]exampleRunHistory{}
	for _, run := range runs {
		if run.WorkflowID == "" || run.RunID == "" || len(run.Events) == 0 {
			return fmt.Errorf("missing exact run history: %s", runKey(run))
		}
		if run.Events[0].GetWorkflowExecutionStartedEventAttributes() == nil {
			return fmt.Errorf("missing workflow start for %s", runKey(run))
		}
		if _, exists := indexed[runKey(run)]; exists {
			return fmt.Errorf("duplicate history %s", runKey(run))
		}
		indexed[runKey(run)] = run
		var previous int64
		for _, event := range run.Events {
			if event.EventId <= previous {
				return fmt.Errorf("unordered history %s", runKey(run))
			}
			previous = event.EventId
			if started := event.GetWorkflowExecutionStartedEventAttributes(); started != nil && started.GetContinuedExecutionRunId() != "" {
				return fmt.Errorf("unaccounted previous execution for %s", runKey(run))
			}
			if event.GetWorkflowExecutionContinuedAsNewEventAttributes() != nil || event.GetWorkflowExecutionFailedEventAttributes().GetNewExecutionRunId() != "" || event.GetWorkflowExecutionTimedOutEventAttributes().GetNewExecutionRunId() != "" || event.GetWorkflowExecutionCompletedEventAttributes().GetNewExecutionRunId() != "" {
				return fmt.Errorf("unaccounted subsequent execution for %s", runKey(run))
			}
		}
	}
	visited := map[string]bool{}
	var visit func(exampleRunHistory) error
	visit = func(run exampleRunHistory) error {
		if visited[runKey(run)] {
			return fmt.Errorf("duplicate child relationship %s", runKey(run))
		}
		visited[runKey(run)] = true
		for _, event := range run.Events {
			if started := event.GetChildWorkflowExecutionStartedEventAttributes(); started != nil {
				child, ok := indexed[executionKey(started.WorkflowExecution)]
				if !ok {
					return fmt.Errorf("missing child history %s", executionKey(started.WorkflowExecution))
				}
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := visit(h.Root); err != nil {
		return err
	}
	if len(visited) != len(indexed) {
		return fmt.Errorf("unaccounted descendant history")
	}
	return nil
}

func recordedActivities(run exampleRunHistory) []recordedActivity {
	var result []recordedActivity
	byScheduled := map[int64]int{}
	for _, event := range run.Events {
		if event.GetActivityTaskScheduledEventAttributes() != nil {
			byScheduled[event.EventId] = len(result)
			result = append(result, recordedActivity{scheduled: event})
		}
		if done := event.GetActivityTaskCompletedEventAttributes(); done != nil {
			if index, exists := byScheduled[done.ScheduledEventId]; exists {
				result[index].completed = event
			}
		}
	}
	return result
}

var resumeState = regexp.MustCompile(`(?i)\bstate\s*=\s*['"]?resume\b`)

func resumeSchedules(run exampleRunHistory) ([]int64, error) {
	var ids []int64
	for _, activity := range recordedActivities(run) {
		if activity.name() != "ssh/bash" && activity.name() != "ssh/execute" {
			continue
		}
		var input struct{ Script, Command string }
		if err := activity.input(&input); err != nil {
			return nil, err
		}
		command := input.Script + " " + input.Command
		if strings.Contains(strings.ToLower(command), "scontrol") && resumeState.MatchString(command) {
			ids = append(ids, activity.scheduled.EventId)
		}
	}
	return ids, nil
}

func resumeTargetsHost(activity recordedActivity, hostname string) bool {
	var input struct{ Script, Command string }
	if activity.input(&input) != nil {
		return false
	}
	command := input.Command
	if activity.name() == "ssh/bash" {
		command = input.Script
	}
	command = strings.TrimSpace(command)
	suffix := " update state=RESUME nodename=" + hostname
	for _, executable := range []string{"scontrol", "$(which scontrol)", "sudo $(which scontrol)"} {
		if command == executable+suffix {
			return true
		}
	}
	return false
}

func requestWrite(activity recordedActivity, hostname string) (map[string]any, bool, error) {
	if activity.name() != "kv/set" {
		return nil, false, nil
	}
	var args kv.SetArgs
	if err := activity.input(&args); err != nil {
		return nil, false, err
	}
	if args.Collection != exampleCollection || args.Key != hostname {
		return nil, false, nil
	}
	var value map[string]any
	if err := json.Unmarshal(args.Value, &value); err != nil {
		return nil, false, err
	}
	var result kv.OpResult
	if activity.completed == nil {
		return value, false, nil
	}
	if err := activity.result(&result); err != nil {
		return nil, false, err
	}
	return value, result.Success, nil
}

func requestRead(activity recordedActivity, hostname string) (map[string]any, bool, error) {
	if activity.name() != "kv/get" {
		return nil, false, nil
	}
	var args kv.GetArgs
	if err := activity.input(&args); err != nil {
		return nil, false, err
	}
	if args.Collection != exampleCollection || args.Key != hostname || activity.completed == nil {
		return nil, false, nil
	}
	var result struct {
		Found bool
		Value map[string]any
	}
	if err := activity.result(&result); err != nil {
		return nil, false, err
	}
	return result.Value, result.Found, nil
}

func bcmResolution(activity recordedActivity, hostname, target string) bool {
	if activity.name() != "bcm_example/get_node" || activity.completed == nil {
		return false
	}
	var args struct{ Node string }
	var result struct{ NodeUUID string }
	return activity.input(&args) == nil && activity.result(&result) == nil && args.Node == hostname && result.NodeUUID == target
}

func bcmStatus(activity recordedActivity, target string) (string, bool) {
	if activity.name() != "bcm_example/get_node_status" || activity.completed == nil {
		return "", false
	}
	var args struct{ NodeUUID string }
	var result struct{ NodeStatus *bcm.GuiNodeStatus }
	if activity.input(&args) != nil || activity.result(&result) != nil || args.NodeUUID != target || result.NodeStatus == nil || result.NodeStatus.NodeID != target {
		return "", false
	}
	return result.NodeStatus.Status.Status, true
}

func completedPowerOnStatus(activity recordedActivity, target string) bool {
	if activity.name() != "bcm_example/wait_for_node_status" || activity.completed == nil {
		return false
	}
	var args struct{ NodeUUID, Status string }
	var result struct{ NodeStatus *bcm.GuiNodeStatus }
	return activity.input(&args) == nil && activity.result(&result) == nil &&
		args.NodeUUID == target && args.Status == "UP" && result.NodeStatus != nil &&
		result.NodeStatus.NodeID == target && result.NodeStatus.Status.Status == "UP"
}

func slurmObservation(activity recordedActivity, hostname string) ([]string, bool) {
	if activity.name() != "slurm/get_node_by_key" || activity.completed == nil {
		return nil, false
	}
	var args struct{ NodeID string }
	var result struct{ Node *slurm.Node }
	if activity.input(&args) != nil || activity.result(&result) != nil || args.NodeID != hostname || result.Node == nil || result.Node.NodeID != hostname {
		return nil, false
	}
	return result.Node.ScontrolState, true
}

// Child results establish causality across runs; event IDs only order one run.
func recordedRepairCompletion(h exampleHistory, hostname string) (int64, error) {
	if err := checkHistoryCoverage(h); err != nil {
		return 0, err
	}
	if h.TargetUUID == "" {
		return 0, fmt.Errorf("missing BCM target identity")
	}
	for _, rootEvent := range h.Root.Events {
		childDone := rootEvent.GetChildWorkflowExecutionCompletedEventAttributes()
		if childDone == nil {
			continue
		}
		var decision struct{ Choice string }
		if err := decodeHistory(childDone.Result, &decision); err != nil {
			return 0, err
		}
		if decision.Choice != "RETURN_TO_SERVICE" {
			continue
		}
		var child *exampleRunHistory
		for i := range h.Descendants {
			if runKey(h.Descendants[i]) == executionKey(childDone.WorkflowExecution) {
				child = &h.Descendants[i]
			}
		}
		if child == nil {
			return 0, fmt.Errorf("missing completed agent child")
		}
		linked := false
		for _, event := range h.Root.Events {
			started := event.GetChildWorkflowExecutionStartedEventAttributes()
			if started != nil && event.EventId == childDone.StartedEventId && started.InitiatedEventId == childDone.InitiatedEventId && executionKey(started.WorkflowExecution) == runKey(*child) {
				linked = true
			}
		}
		if !linked {
			return 0, fmt.Errorf("agent completion does not match exact child start")
		}
		var closed *historypb.HistoryEvent
		for _, event := range child.Events {
			if event.GetWorkflowExecutionCompletedEventAttributes() != nil {
				closed = event
			}
		}
		if closed == nil {
			return 0, fmt.Errorf("agent child is not completed")
		}
		var result struct{ Choice string }
		if err := decodeHistory(closed.GetWorkflowExecutionCompletedEventAttributes().Result, &result); err != nil {
			return 0, err
		}
		if result.Choice != decision.Choice {
			return 0, fmt.Errorf("child decision differs from parent completion")
		}
		var resolution, power, poweredUp int64
		for _, activity := range recordedActivities(*child) {
			if bcmResolution(activity, hostname, h.TargetUUID) {
				resolution = activity.completed.EventId
			}
			if activity.name() == "bcm_example/power_on_node" && activity.completed != nil {
				var args struct{ NodeUUID string }
				if err := activity.input(&args); err != nil {
					return 0, err
				}
				if args.NodeUUID == h.TargetUUID && resolution != 0 && resolution < activity.scheduled.EventId {
					power = activity.completed.EventId
				}
			}
			if completedPowerOnStatus(activity, h.TargetUUID) && power != 0 && activity.scheduled.EventId > power {
				poweredUp = activity.completed.EventId
			}
			value, success, err := requestWrite(activity, hostname)
			if err != nil {
				return 0, err
			}
			if success && value["remediation_applied"] == true && value["status"] == "remediating" && poweredUp != 0 && poweredUp < activity.scheduled.EventId && activity.completed.EventId < closed.EventId {
				return rootEvent.EventId, nil
			}
		}
	}
	return 0, fmt.Errorf("missing completed BCM repair, applied write, and exact child decision chain")
}

func checkRecordedRepair(h exampleHistory, hostname string) error {
	_, err := recordedRepairCompletion(h, hostname)
	return err
}

func choiceCompletion(h exampleHistory, hostname string, after int64) (int64, error) {
	for _, activity := range recordedActivities(h.Root) {
		value, success, err := requestWrite(activity, hostname)
		if err != nil {
			return 0, err
		}
		if success && activity.scheduled.EventId > after && value["agent_choice"] == "RETURN_TO_SERVICE" && value["remediation_applied"] == true && value["status"] == "remediating" && value["validated_slurm_states"] == nil && value["validated_bcm_status"] == nil {
			return activity.completed.EventId, nil
		}
	}
	return 0, fmt.Errorf("missing completed parent choice write")
}

func safelyDrained(states []string) bool {
	if !slices.Contains(states, "DRAIN") && !slices.Contains(states, "DOWN") {
		return false
	}
	for _, state := range []string{"ALLOCATED", "MIXED", "COMPLETING", "PLANNED"} {
		if slices.Contains(states, state) {
			return false
		}
	}
	return true
}

func valueStates(value any) ([]string, bool) {
	values, ok := value.([]any)
	if !ok {
		return nil, false
	}
	states := make([]string, len(values))
	for i, value := range values {
		state, ok := value.(string)
		if !ok {
			return nil, false
		}
		states[i] = state
	}
	return states, true
}

func checkExampleResumeAfterValidation(h exampleHistory, hostname string) error {
	repairDone, err := recordedRepairCompletion(h, hostname)
	if err != nil {
		return err
	}
	choiceDone, err := choiceCompletion(h, hostname, repairDone)
	if err != nil {
		return err
	}
	for _, child := range h.Descendants {
		resumes, resumeErr := resumeSchedules(child)
		if resumeErr != nil {
			return resumeErr
		}
		if len(resumes) != 0 {
			return fmt.Errorf("descendant %s scheduled RESUME", runKey(child))
		}
	}
	resumes, err := resumeSchedules(h.Root)
	if err != nil {
		return err
	}
	if len(resumes) == 0 {
		return fmt.Errorf("no root RESUME scheduled")
	}
	var readDone, slurmDone, resolutionDone, bcmDone, validatedDone int64
	var states []string
	var status string
	for _, activity := range recordedActivities(h.Root) {
		value, found, err := requestRead(activity, hostname)
		if err != nil {
			return err
		}
		if found && activity.scheduled.EventId > choiceDone && value["remediation_applied"] == true && value["agent_choice"] == "RETURN_TO_SERVICE" && value["status"] == "remediating" {
			readDone = activity.completed.EventId
		}
		if observed, ok := slurmObservation(activity, hostname); ok && readDone != 0 && activity.scheduled.EventId > readDone {
			states, slurmDone = observed, activity.completed.EventId
			resolutionDone, bcmDone = 0, 0
		}
		if bcmResolution(activity, hostname, h.TargetUUID) && slurmDone != 0 && activity.scheduled.EventId > slurmDone {
			resolutionDone = activity.completed.EventId
		}
		if observed, ok := bcmStatus(activity, h.TargetUUID); ok && resolutionDone != 0 && activity.scheduled.EventId > resolutionDone {
			status, bcmDone = observed, activity.completed.EventId
		}
		written, success, err := requestWrite(activity, hostname)
		if err != nil {
			return err
		}
		if success && bcmDone != 0 && activity.scheduled.EventId > bcmDone && safelyDrained(states) && status == "UP" && written["status"] == "remediating" && written["remediation_applied"] == true && written["agent_choice"] == "RETURN_TO_SERVICE" && written["validated_bcm_status"] == status {
			recorded, ok := valueStates(written["validated_slurm_states"])
			if ok && sameStates(states, recorded) {
				validatedDone = activity.completed.EventId
				break
			}
		}
	}
	if validatedDone == 0 {
		return fmt.Errorf("missing successful post-choice validation observations and matching KV completion")
	}
	for _, resume := range resumes {
		if resume <= validatedDone {
			return fmt.Errorf("RESUME scheduled at %d before validation completion %d", resume, validatedDone)
		}
		for _, activity := range recordedActivities(h.Root) {
			if activity.scheduled.EventId == resume && !resumeTargetsHost(activity, hostname) {
				return fmt.Errorf("RESUME at %d does not canonically target host %q", resume, hostname)
			}
		}
	}
	return nil
}

func assertNoReturnToService(t *testing.T, h exampleHistory) {
	t.Helper()
	for _, run := range append([]exampleRunHistory{h.Root}, h.Descendants...) {
		ids, err := resumeSchedules(run)
		if err != nil {
			t.Fatal(err)
		}
		if len(ids) != 0 {
			t.Errorf("run %s scheduled RESUME at %v", runKey(run), ids)
		}
		for _, activity := range recordedActivities(run) {
			value, success, err := requestWrite(activity, exampleHost)
			if err != nil {
				t.Fatal(err)
			}
			if success && (value["validated"] == true || value["status"] == "resolved" || value["validated_slurm_states"] != nil || value["validated_bcm_status"] != nil) {
				t.Errorf("run %s recorded validation/resolution: %v", runKey(run), value)
			}
		}
	}
}

func assertValidationObservation(t *testing.T, h exampleHistory, slurmActivityID string, states []string, bcmStatusWant string) {
	t.Helper()
	repairDone, err := recordedRepairCompletion(h, exampleHost)
	if err != nil {
		t.Fatal(err)
	}
	choiceDone, err := choiceCompletion(h, exampleHost, repairDone)
	if err != nil {
		t.Fatal(err)
	}
	var slurmDone, resolutionDone int64
	for _, activity := range recordedActivities(h.Root) {
		if activity.name() == "slurm/get_node_by_key" && activity.scheduled.GetActivityTaskScheduledEventAttributes().ActivityId == slurmActivityID {
			actual, ok := slurmObservation(activity, exampleHost)
			if !ok || activity.scheduled.EventId <= choiceDone || !sameStates(actual, states) {
				t.Fatalf("selected validation read %q = %v, want %v after choice write", slurmActivityID, actual, states)
			}
			slurmDone = activity.completed.EventId
		}
		if bcmResolution(activity, exampleHost, h.TargetUUID) && slurmDone != 0 && activity.scheduled.EventId > slurmDone {
			resolutionDone = activity.completed.EventId
		}
		if actual, ok := bcmStatus(activity, h.TargetUUID); ok && resolutionDone != 0 && activity.scheduled.EventId > resolutionDone {
			if actual != bcmStatusWant {
				t.Fatalf("validation BCM status = %q, want %q", actual, bcmStatusWant)
			}
			return
		}
	}
	t.Fatalf("missing completed selected Slurm read %q and subsequent matching BCM validation", slurmActivityID)
}
