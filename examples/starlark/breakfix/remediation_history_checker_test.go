// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	commonpb "go.temporal.io/api/common/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kv"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

type historyBuilder struct {
	t   *testing.T
	run exampleRunHistory
}

type syntheticHistory struct {
	exampleHistory
	inspection      recordedActivity
	validationRead  recordedActivity
	choiceWrite     recordedActivity
	validationWrite recordedActivity
	appliedWrite    recordedActivity
	powerCall       recordedActivity
	powerStatus     recordedActivity
}

func (b *historyBuilder) add(attributes any) *historypb.HistoryEvent {
	b.t.Helper()
	event := &historypb.HistoryEvent{EventId: int64(len(b.run.Events)+1) * 10}
	switch attributes := attributes.(type) {
	case *historypb.WorkflowExecutionStartedEventAttributes:
		event.Attributes = &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: attributes}
	case *historypb.ActivityTaskScheduledEventAttributes:
		event.Attributes = &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: attributes}
	case *historypb.ActivityTaskCompletedEventAttributes:
		event.Attributes = &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: attributes}
	case *historypb.ChildWorkflowExecutionStartedEventAttributes:
		event.Attributes = &historypb.HistoryEvent_ChildWorkflowExecutionStartedEventAttributes{ChildWorkflowExecutionStartedEventAttributes: attributes}
	case *historypb.ChildWorkflowExecutionCompletedEventAttributes:
		event.Attributes = &historypb.HistoryEvent_ChildWorkflowExecutionCompletedEventAttributes{ChildWorkflowExecutionCompletedEventAttributes: attributes}
	case *historypb.WorkflowExecutionCompletedEventAttributes:
		event.Attributes = &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: attributes}
	default:
		b.t.Fatalf("unsupported history attributes %T", attributes)
	}
	b.run.Events = append(b.run.Events, event)
	return event
}

func historyPayload(t *testing.T, value any) *commonpb.Payloads {
	t.Helper()
	codec := converter.NewCodecDataConverter(converter.GetDefaultDataConverter(), converter.NewZlibCodec(converter.ZlibCodecOptions{AlwaysEncode: true}))
	payloads, err := codec.ToPayloads(value)
	if err != nil {
		t.Fatal(err)
	}
	return payloads
}

func (b *historyBuilder) activity(name string, input, result any) recordedActivity {
	b.t.Helper()
	scheduled := b.add(&historypb.ActivityTaskScheduledEventAttributes{ActivityId: fmt.Sprint(len(b.run.Events)), ActivityType: &commonpb.ActivityType{Name: name}, Input: historyPayload(b.t, input)})
	completed := b.add(&historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: scheduled.EventId, Result: historyPayload(b.t, result)})
	return recordedActivity{scheduled: scheduled, completed: completed}
}

func (b *historyBuilder) set(value map[string]any) recordedActivity {
	b.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		b.t.Fatal(err)
	}
	return b.activity("kv/set", kv.SetArgs{Collection: exampleCollection, Key: exampleHost, Value: data}, kv.OpResult{Success: true})
}

func syntheticExampleHistory(t *testing.T) syntheticHistory {
	t.Helper()
	const target = "example-node-uuid"
	var h syntheticHistory
	child := historyBuilder{t: t, run: exampleRunHistory{WorkflowID: "agent", RunID: "agent-run"}}
	child.add(&historypb.WorkflowExecutionStartedEventAttributes{})
	child.activity("bcm_example/get_node", map[string]any{"Node": exampleHost}, map[string]any{"NodeUUID": target})
	h.powerCall = child.activity("bcm_example/power_on_node", map[string]any{"NodeUUID": target}, struct{}{})
	h.powerStatus = child.activity("bcm_example/wait_for_node_status", map[string]any{"NodeUUID": target, "Status": "UP"}, map[string]any{"NodeStatus": &bcm.GuiNodeStatus{NodeID: target, Status: bcm.DeviceStatus{Status: "UP"}}})
	applied := map[string]any{"status": "remediating", "remediation_applied": true}
	h.appliedWrite = child.set(applied)
	decision := map[string]any{"choice": "RETURN_TO_SERVICE"}
	child.add(&historypb.WorkflowExecutionCompletedEventAttributes{Result: historyPayload(t, decision)})
	root := historyBuilder{t: t, run: exampleRunHistory{WorkflowID: "remediation", RunID: "remediation-run"}}
	root.add(&historypb.WorkflowExecutionStartedEventAttributes{})
	// Earlier inspection must never satisfy the later validation phase.
	h.inspection = root.activity("slurm/get_node_by_key", map[string]any{"NodeID": exampleHost}, map[string]any{"Node": &slurm.Node{NodeID: exampleHost, ScontrolState: []string{"DRAIN", "IDLE"}}})
	execution := &commonpb.WorkflowExecution{WorkflowId: child.run.WorkflowID, RunId: child.run.RunID}
	started := root.add(&historypb.ChildWorkflowExecutionStartedEventAttributes{InitiatedEventId: 1, WorkflowExecution: execution})
	root.add(&historypb.ChildWorkflowExecutionCompletedEventAttributes{InitiatedEventId: 1, StartedEventId: started.EventId, WorkflowExecution: execution, Result: historyPayload(t, decision)})
	choice := map[string]any{"status": "remediating", "remediation_applied": true, "agent_choice": "RETURN_TO_SERVICE"}
	h.choiceWrite = root.set(choice)
	root.activity("kv/get", kv.GetArgs{Collection: exampleCollection, Key: exampleHost}, kv.GetResult{Found: true, Value: choice})
	h.validationRead = root.activity("slurm/get_node_by_key", map[string]any{"NodeID": exampleHost}, map[string]any{"Node": &slurm.Node{NodeID: exampleHost, ScontrolState: []string{"DRAIN", "IDLE"}}})
	root.activity("bcm_example/get_node", map[string]any{"Node": exampleHost}, map[string]any{"NodeUUID": target})
	root.activity("bcm_example/get_node_status", map[string]any{"NodeUUID": target}, map[string]any{"NodeStatus": &bcm.GuiNodeStatus{NodeID: target, Status: bcm.DeviceStatus{Status: "UP"}}})
	h.validationWrite = root.set(map[string]any{"status": "remediating", "remediation_applied": true, "agent_choice": "RETURN_TO_SERVICE", "validated_slurm_states": []string{"IDLE", "DRAIN"}, "validated_bcm_status": "UP"})
	root.add(&historypb.ActivityTaskScheduledEventAttributes{ActivityId: "resume", ActivityType: &commonpb.ActivityType{Name: "ssh/execute"}, Input: historyPayload(t, map[string]any{"command": "scontrol update state=RESUME nodename=" + exampleHost})})
	h.exampleHistory = exampleHistory{Root: root.run, Descendants: []exampleRunHistory{child.run}, TargetUUID: target}
	return h
}

func insertEarlyResume(t *testing.T, run *exampleRunHistory, activityName string) {
	t.Helper()
	field := "command"
	if activityName == "ssh/bash" {
		field = "script"
	}
	event := &historypb.HistoryEvent{EventId: 11, Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{ActivityId: "early-resume", ActivityType: &commonpb.ActivityType{Name: activityName}, Input: historyPayload(t, map[string]any{field: "scontrol update State='RESUME' NodeName=" + exampleHost})}}}
	run.Events = append(run.Events[:1], append([]*historypb.HistoryEvent{event}, run.Events[1:]...)...)
}

func removeActivityCompletion(t *testing.T, run *exampleRunHistory, activity recordedActivity) {
	t.Helper()
	for i, event := range run.Events {
		if event == activity.completed {
			run.Events = append(run.Events[:i], run.Events[i+1:]...)
			return
		}
	}
	t.Fatalf("activity completion anchor %q is missing from run %s", activity.name(), runKey(*run))
}

func TestExampleHistoryChecker(t *testing.T) {
	cases := []struct {
		name, want string
		mutate     func(*testing.T, *syntheticHistory)
	}{
		{name: "valid_chain"},
		{name: "canonical_bash_resume", mutate: func(t *testing.T, h *syntheticHistory) {
			scheduled := h.Root.Events[len(h.Root.Events)-1].GetActivityTaskScheduledEventAttributes()
			scheduled.ActivityType.Name = "ssh/bash"
			scheduled.Input = historyPayload(t, map[string]any{"script": "sudo $(which scontrol) update state=RESUME nodename=" + exampleHost})
		}},
		{name: "early_execute_and_late_resume", want: "before validation", mutate: func(t *testing.T, h *syntheticHistory) { insertEarlyResume(t, &h.Root, "ssh/execute") }},
		{name: "early_bash_and_late_resume", want: "before validation", mutate: func(t *testing.T, h *syntheticHistory) { insertEarlyResume(t, &h.Root, "ssh/bash") }},
		{name: "descendant_resume", want: "descendant", mutate: func(t *testing.T, h *syntheticHistory) { insertEarlyResume(t, &h.Descendants[0], "ssh/bash") }},
		{name: "missing_choice_write_completion", want: "parent choice write", mutate: func(t *testing.T, h *syntheticHistory) {
			removeActivityCompletion(t, &h.Root, h.choiceWrite)
		}},
		{name: "missing_validation_write_completion", want: "validation observations", mutate: func(t *testing.T, h *syntheticHistory) {
			removeActivityCompletion(t, &h.Root, h.validationWrite)
		}},
		{name: "earlier_inspection_cannot_substitute", want: "validation observations", mutate: func(t *testing.T, h *syntheticHistory) {
			removeActivityCompletion(t, &h.Root, h.validationRead)
		}},
		{name: "unhealthy_completed_read", want: "validation observations", mutate: func(t *testing.T, h *syntheticHistory) {
			for _, activity := range []recordedActivity{h.inspection, h.validationRead} {
				activity.completed.GetActivityTaskCompletedEventAttributes().Result = historyPayload(t, map[string]any{"Node": &slurm.Node{NodeID: exampleHost, ScontrolState: []string{"ALLOCATED", "DRAIN"}}})
			}
		}},
		{name: "mixed_with_matching_validation_record", want: "validation observations", mutate: func(t *testing.T, h *syntheticHistory) {
			states := []string{"MIXED", "DRAIN"}
			h.validationRead.completed.GetActivityTaskCompletedEventAttributes().Result = historyPayload(t, map[string]any{"Node": &slurm.Node{NodeID: exampleHost, ScontrolState: states}})
			value, _, err := requestWrite(h.validationWrite, exampleHost)
			if err != nil {
				t.Fatal(err)
			}
			value["validated_slurm_states"] = states
			data, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			h.validationWrite.scheduled.GetActivityTaskScheduledEventAttributes().Input = historyPayload(t, kv.SetArgs{Collection: exampleCollection, Key: exampleHost, Value: data})
		}},
		{name: "missing_applied_write_completion", want: "completed BCM repair", mutate: func(t *testing.T, h *syntheticHistory) {
			removeActivityCompletion(t, &h.Descendants[0], h.appliedWrite)
		}},
		{name: "wrong_power_target", want: "completed BCM repair", mutate: func(t *testing.T, h *syntheticHistory) {
			h.powerCall.scheduled.GetActivityTaskScheduledEventAttributes().Input = historyPayload(t, map[string]any{"NodeUUID": "other-node"})
		}},
		{name: "missing_power_status_completion", want: "completed BCM repair", mutate: func(t *testing.T, h *syntheticHistory) {
			removeActivityCompletion(t, &h.Descendants[0], h.powerStatus)
		}},
		{name: "power_status_down", want: "completed BCM repair", mutate: func(t *testing.T, h *syntheticHistory) {
			h.powerStatus.completed.GetActivityTaskCompletedEventAttributes().Result = historyPayload(t, map[string]any{"NodeStatus": &bcm.GuiNodeStatus{NodeID: h.TargetUUID, Status: bcm.DeviceStatus{Status: "DOWN"}}})
		}},
		{name: "extra_other_node_resume", want: "target host", mutate: func(t *testing.T, h *syntheticHistory) {
			root := historyBuilder{t: t, run: h.Root}
			root.add(&historypb.ActivityTaskScheduledEventAttributes{ActivityId: "other-resume", ActivityType: &commonpb.ActivityType{Name: "ssh/bash"}, Input: historyPayload(t, map[string]any{"script": "$(which scontrol) update state=RESUME nodename=other-node"})})
			h.Root = root.run
		}},
		{name: "missing_child", want: "missing child history", mutate: func(_ *testing.T, h *syntheticHistory) { h.Descendants = nil }},
		{name: "unfinished_child", want: "agent child is not completed", mutate: func(_ *testing.T, h *syntheticHistory) {
			h.Descendants[0].Events = h.Descendants[0].Events[:len(h.Descendants[0].Events)-1]
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			h := syntheticExampleHistory(t)
			if test.mutate != nil {
				test.mutate(t, &h)
			}
			err := checkExampleResumeAfterValidation(h.exampleHistory, exampleHost)
			if test.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("checker error = %v, want %q", err, test.want)
			}
		})
	}
}
