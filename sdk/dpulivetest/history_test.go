// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package dpulivetest

import (
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
)

func historyEvent(id int64, attributes any) *historypb.HistoryEvent {
	e := &historypb.HistoryEvent{EventId: id, EventTime: timestamppb.New(time.Now())}
	switch a := attributes.(type) {
	case *historypb.ActivityTaskScheduledEventAttributes:
		e.Attributes = &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: a}
	case *historypb.ActivityTaskStartedEventAttributes:
		e.Attributes = &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: a}
	case *historypb.ActivityTaskFailedEventAttributes:
		e.Attributes = &historypb.HistoryEvent_ActivityTaskFailedEventAttributes{ActivityTaskFailedEventAttributes: a}
	case *historypb.ActivityTaskCompletedEventAttributes:
		e.Attributes = &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: a}
	}
	return e
}

func payload(t *testing.T, value any) *commonpb.Payloads {
	t.Helper()
	p, err := converter.GetDefaultDataConverter().ToPayloads(value)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHistoryRequiresTheApprovedBranchAndOneAttempt(t *testing.T) {
	for _, fault := range []string{"foreign-host", "wrong-mode", "wrong-action", "automatic-retry"} {
		t.Run(fault, func(t *testing.T) {
			tc := fixtureCase("firmware", "recovery")
			args := nico.DpuReprovisionArgs{DataHall: tc.DataHall, Mode: "Set", DpuTargetRequest: nico.DpuTargetRequest{HostMachineID: tc.HostID, DpuMachineID: tc.DpuIDs[0], SiteID: tc.SiteID}}
			name := "nico/dpu_reprovision"
			attempts := int32(1)
			switch fault {
			case "foreign-host":
				args.HostMachineID = "foreign-host"
			case "wrong-mode":
				args.Mode = "Clear"
			case "wrong-action":
				name = "nico/dpu_power"
			case "automatic-retry":
				attempts = 2
			}
			events := []*historypb.HistoryEvent{historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: name}, Input: payload(t, args), RetryPolicy: &commonpb.RetryPolicy{MaximumAttempts: attempts}})}
			if _, err := parseHistory(tc, "workflow", "run", events); err == nil {
				t.Fatal("unsafe action history accepted")
			}
		})
	}
}

func TestHistoryRequiresVerifiedOwnerAndPriorObservations(t *testing.T) {
	for _, fault := range []string{"foreign-run", "foreign-target", "missing-observations", "too-early"} {
		t.Run(fault, func(t *testing.T) {
			tc := fixtureCase("restart", "recovery")
			now := time.Now()
			e := &dpurecovery.Result{Recovered: true, Reason: "stable_health", WorkflowID: "workflow", RunID: "run", HostMachineID: tc.HostID, DpuMachineIDs: tc.DpuIDs, SiteID: tc.SiteID, DataHall: tc.DataHall, IncidentKey: "incident", Action: tc.Action, StartedAt: now.Add(-time.Minute), VerifiedAt: now.Add(-time.Second), ValidUntil: now.Add(time.Minute)}
			switch fault {
			case "foreign-run":
				e.RunID = "foreign-run"
			case "foreign-target":
				e.HostMachineID = "foreign-host"
			case "too-early":
				e.VerifiedAt = e.StartedAt.Add(time.Second)
			}
			events := []*historypb.HistoryEvent{historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "claim/complete_dpu_recovery"}, Input: payload(t, struct{ Evidence *dpurecovery.Result }{e})}), historyEvent(2, &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: 1, Result: payload(t, struct{ Completed bool }{true})})}
			if _, err := parseHistory(tc, "workflow", "run", events); err == nil {
				t.Fatal("completion with invalid evidence accepted")
			}
		})
	}
}

func TestRecoveryActivitiesKeepRunLocalReferences(t *testing.T) {
	tc := fixtureCase("restart", "recovery")
	parent := historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "nico/dpu_power"}})
	combined := []*historypb.HistoryEvent{parent}
	for range 2 {
		child := []*historypb.HistoryEvent{
			historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "nico/read_dpu_recovery"}}),
			historyEvent(2, &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: 1}),
			{EventId: 3, Attributes: &historypb.HistoryEvent_WorkflowExecutionContinuedAsNewEventAttributes{WorkflowExecutionContinuedAsNewEventAttributes: &historypb.WorkflowExecutionContinuedAsNewEventAttributes{NewExecutionRunId: "next"}}},
		}
		var err error
		combined, err = appendRecoveryActivities(tc, combined, child)
		if err != nil {
			t.Fatal(err)
		}
		scheduled, completed := combined[len(combined)-2], combined[len(combined)-1]
		if scheduled.GetEventId() == parent.GetEventId() || completed.GetActivityTaskCompletedEventAttributes().GetScheduledEventId() != scheduled.GetEventId() {
			t.Fatal("child activity references collided with another run")
		}
		if child[0].GetEventId() != 1 || child[1].GetActivityTaskCompletedEventAttributes().GetScheduledEventId() != 1 {
			t.Fatal("source history was mutated")
		}
	}
	if len(combined) != 5 {
		t.Fatal("child continuation events changed parent status")
	}
}

func TestRecoveryActivitiesRejectActionsAndMissingSchedules(t *testing.T) {
	tc := fixtureCase("restart", "recovery")
	for _, events := range [][]*historypb.HistoryEvent{
		{historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "nico/dpu_power"}})},
		{historyEvent(2, &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: 1})},
	} {
		if _, err := appendRecoveryActivities(tc, nil, events); err == nil {
			t.Fatal("unsafe recovery child history accepted")
		}
	}
}

func TestRecoveryActivitiesOmitDynamicConfiguration(t *testing.T) {
	tc := fixtureCase("restart", "recovery")
	for _, failed := range []bool{false, true} {
		setupResult := historyEvent(3, &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: 1, Result: payload(t, "fixture-only-sensitive-config")})
		if failed {
			setupResult = historyEvent(3, &historypb.ActivityTaskFailedEventAttributes{ScheduledEventId: 1})
		}
		events := []*historypb.HistoryEvent{
			historyEvent(1, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "__maestro__/get_dynamic_config"}}),
			historyEvent(2, &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: 1}), setupResult,
			historyEvent(4, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "nico/read_dpu_recovery"}}),
			historyEvent(5, &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: 4, Result: payload(t, nico.DpuRecoverySample{})}),
		}
		combined, err := appendRecoveryActivities(tc, nil, events)
		if err != nil {
			t.Fatal(err)
		}
		if len(combined) != 2 || combined[0].GetActivityTaskScheduledEventAttributes().GetActivityType().GetName() != "nico/read_dpu_recovery" || combined[1].GetActivityTaskCompletedEventAttributes().GetScheduledEventId() != combined[0].GetEventId() {
			t.Fatal("dynamic setup was retained or recovery references were lost")
		}
		// Recognizing setup must not allow subsequent disruptive operations.
		events = append(events, historyEvent(6, &historypb.ActivityTaskScheduledEventAttributes{ActivityType: &commonpb.ActivityType{Name: "nico/dpu_power"}}))
		if _, err = appendRecoveryActivities(tc, nil, events); err == nil {
			t.Fatal("dynamic child with a disruptive action accepted")
		}
	}
}
