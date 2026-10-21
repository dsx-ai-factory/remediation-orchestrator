// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"fmt"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"

	"github.com/neilotoole/slogt"
)

type NodeRoutedTest struct {
	Name              string
	HistoryEvents     []*history.NodeHistory
	HistoryEventIndex int
	RouteClass        RouteClass
	ExpectedResult    RouteResult
	ExpectedComment   string
}

func TestDetermineDecisionCorrectness(t *testing.T) {
	currentTime := time.Now()

	testCases := []NodeRoutedTest{
		{
			Name: "Assigned to operator and exited breakfix",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			HistoryEventIndex: 1,
			RouteClass:        RouteClassOperator,
			ExpectedResult:    RouteResultCorrectly,
			ExpectedComment:   "Routed to operator correctly",
		},
		{
			Name: "Assigned to operator and sent to provider",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			RouteClass:      RouteClassOperator,
			ExpectedResult:  RouteResultCorrectly,
			ExpectedComment: "Routed to operator correctly",
		},
		{
			Name: "Assigned to provider, validated, then exited breakfix",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			RouteClass:      RouteClassProvider,
			ExpectedResult:  RouteResultCorrectly,
			ExpectedComment: "Routed to provider correctly",
		},
		{
			Name: "Assigned to provider and exited breakfix",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime,
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			RouteClass:      RouteClassProvider,
			ExpectedResult:  RouteResultCorrectly,
			ExpectedComment: "Routed to provider correctly",
		},
		{
			Name: "Assigned to provider and sent to operator",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType: history.ASSIGNED_TO_PROVIDER,
					Tags: map[string]string{
						"status": "OPEN",
					},
					OccurredAt: currentTime,
				},
				{
					EventType: history.ASSIGNED_TO_PROVIDER,
					Tags: map[string]string{
						"status": "CLOSED",
					},
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			RouteClass:      RouteClassProvider,
			ExpectedResult:  RouteResultCorrectly,
			ExpectedComment: "Routed to provider correctly",
		},
		{
			Name: "Quarantine then exited breakfix is correct",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.QUARANTINE,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			RouteClass:      RouteClassQuarantine,
			ExpectedResult:  RouteResultCorrectly,
			ExpectedComment: "Routed to quarantine correctly",
		},
		{
			Name: "Quarantine then assigned to engineer is incorrect",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.QUARANTINE,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			RouteClass:      RouteClassQuarantine,
			ExpectedResult:  RouteResultIncorrectly,
			ExpectedComment: "Routed to quarantine incorrectly",
		},
		{
			Name: "Assigned to provider and sent to provider again",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType: history.ASSIGNED_TO_PROVIDER,
					Tags: map[string]string{
						"status": "OPEN",
						"ticket": "PROV-001",
					},
					OccurredAt: currentTime,
				},
				{
					EventType: history.ASSIGNED_TO_PROVIDER,
					Tags: map[string]string{
						"status": "OPEN",
						"ticket": "PROV-002",
					},
					OccurredAt: currentTime,
				},
			},
			RouteClass:      RouteClassProvider,
			ExpectedResult:  RouteResultIncorrectly,
			ExpectedComment: "Routed to provider incorrectly",
		},
	}

	cfg := ModuleConfig{}
	cfg.InitDefaults()

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			result, comment := determineDecisionCorrectness(testCase.HistoryEvents, testCase.HistoryEventIndex, testCase.RouteClass, cfg.NodeRoutedConfig)
			if result != testCase.ExpectedResult {
				t.Errorf("expected %v, got %v", testCase.ExpectedResult, result)
			}
			if comment != testCase.ExpectedComment {
				t.Errorf("expected %v, got %v", testCase.ExpectedComment, comment)
			}
		})
	}
}

// test getRoutedRecord
func TestGetRoutedRecord(t *testing.T) {
	currentTime := time.Now()
	testCases := []struct {
		Name                string
		QueuedEvents        []*history.NodeHistory
		TerminateEventIndex int
		ExpectedResult      *RoutedRecord
	}{
		{
			Name:           "No events",
			QueuedEvents:   []*history.NodeHistory{},
			ExpectedResult: nil,
		},
		// Fully automated paths (no human intervention)
		{
			Name: "Entered breakfix and exited breakfix",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Exited breakfix correctly",
			},
		},
		{
			Name: "Automated remediation and exited breakfix",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.AUTOMATED_REMEDIATION,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 2,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Exited breakfix correctly",
			},
		},
		{
			Name: "Validation and exited breakfix",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Exited breakfix correctly",
			},
		},
		// Automation failed paths
		{
			Name: "Assigned to Engineer",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultIncorrectly,
				Comment:      "Automation failed",
			},
		},
		{
			Name: "Agent intervention and assigned to Engineer",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.AUTOMATED_REMEDIATION,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 2,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultIncorrectly,
				Comment:      "Automation failed",
			},
		},
		{
			Name: "Operator to automation and assigned to Engineer",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 3,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultIncorrectly,
				Comment:      "Automation failed",
			},
		},
		// Assigned to operator
		{
			Name: "Assigned to operator and returned to production",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to operator correctly",
			},
		},
		{
			Name: "Assigned to operator and went to provider",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to operator correctly",
			},
		},
		{
			Name: "Assigned to operator and back to operator",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to operator correctly",
			},
		},
		{
			Name: "Assigned to operator and back to engineer",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultIncorrectly,
				Comment:      "Routed to operator incorrectly",
			},
		},
		{
			Name: "Waiting for operator to fix the node",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Waiting for operator to fix the node",
			},
		},
		// Assigned to provider
		{
			Name: "Assigned to provider and returned to production",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to provider correctly",
			},
		},
		{
			Name: "Assigned to provider and returned to production with validation events",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to provider correctly",
			},
		},
		{
			Name: "Assigned to provider and went to operator",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Routed to provider correctly",
			},
		},
		{
			Name: "Assigned to provider and failed in validation",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultIncorrectly,
				Comment:      "Routed to provider incorrectly",
			},
		},
		{
			Name: "Assigned to provider and waiting for provider to fix the node",
			QueuedEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			TerminateEventIndex: 1,
			ExpectedResult: &RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Waiting for provider to fix the node",
			},
		},
	}

	mod := &Module{
		cfg: &ModuleConfig{},
	}
	mod.cfg.InitDefaults()

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			record := mod.getRoutedRecord(testCase.QueuedEvents, testCase.TerminateEventIndex)
			if record == nil {
				if testCase.ExpectedResult != nil {
					t.Fatal("expected record, got nil")
				}
				return
			}
			if record.RoutedResult != testCase.ExpectedResult.RoutedResult {
				t.Errorf("expected %v, got %v", testCase.ExpectedResult.RoutedResult, record.RoutedResult)
			}
			if record.Comment != testCase.ExpectedResult.Comment {
				t.Errorf("expected %v, got %v", testCase.ExpectedResult.Comment, record.Comment)
			}
			if record.RouteClass != testCase.ExpectedResult.RouteClass {
				t.Errorf("expected %v, got %v", testCase.ExpectedResult.RouteClass, record.RouteClass)
			}
		})
	}
}

func TestActivityNodeRouted(t *testing.T) {
	ctx := t.Context()
	logger := slogt.New(t)
	historyModule := createTestModule(t, logger)
	baseTime := time.Date(2026, 5, 15, 12, 0, 0, 0, time.UTC)

	testCases := []struct {
		Hostname       string
		BreakfixID     int
		TerminateEvent string
		TerminateTags  map[string]string
		Want           RoutedRecord
	}{
		{
			Hostname:       "automation-node",
			BreakfixID:     1,
			TerminateEvent: history.EXITED_BREAKFIX,
			Want: RoutedRecord{
				RouteClass:   RouteClassAutomation,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Exited breakfix correctly",
				OccurredAt:   baseTime.Add(1 * time.Minute),
			},
		},
		{
			Hostname:       "operator-node",
			BreakfixID:     2,
			TerminateEvent: history.ASSIGNED_TO_OPERATOR,
			Want: RoutedRecord{
				RouteClass:   RouteClassOperator,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Waiting for operator to fix the node",
				OccurredAt:   baseTime.Add(3 * time.Minute),
			},
		},
		{
			Hostname:       "provider-node",
			BreakfixID:     3,
			TerminateEvent: history.ASSIGNED_TO_PROVIDER,
			TerminateTags:  map[string]string{"status": "OPEN"},
			Want: RoutedRecord{
				RouteClass:   RouteClassProvider,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Waiting for provider to fix the node",
				OccurredAt:   baseTime.Add(5 * time.Minute),
			},
		},
		{
			Hostname:       "quarantine-node",
			BreakfixID:     4,
			TerminateEvent: history.QUARANTINE,
			Want: RoutedRecord{
				RouteClass:   RouteClassQuarantine,
				RoutedResult: RouteResultCorrectly,
				Comment:      "Node held in quarantine",
				OccurredAt:   baseTime.Add(7 * time.Minute),
			},
		},
	}

	events := []*history.NodeHistory{}
	for i, testCase := range testCases {
		initialAt := baseTime.Add(time.Duration(i*2) * time.Minute)
		events = append(events,
			&history.NodeHistory{
				CreatedAt:  initialAt,
				OccurredAt: initialAt,
				Hostname:   testCase.Hostname,
				BreakfixID: testCase.BreakfixID,
				EventType:  history.ENTERED_BREAKFIX,
			},
			&history.NodeHistory{
				CreatedAt:  testCase.Want.OccurredAt,
				OccurredAt: testCase.Want.OccurredAt,
				Hostname:   testCase.Hostname,
				BreakfixID: testCase.BreakfixID,
				EventType:  testCase.TerminateEvent,
				Tags:       testCase.TerminateTags,
			},
		)
	}

	err := historyModule.BatchInsert(ctx, events)
	if err != nil {
		t.Fatalf("failed to insert node history: %v", err)
	}

	cfg := &ModuleConfig{}
	cfg.InitDefaults()
	mod := &Module{
		cfg:           cfg,
		historyModule: historyModule,
		logger:        logger,
	}

	result, err := mod.activityNodeRouted(ctx, nodeRoutedInputArgs{
		From:           baseTime.Add(-time.Minute),
		To:             baseTime.Add(time.Hour),
		LastReportedAt: baseTime.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("activityNodeRouted returned error: %v", err)
	}

	if result.Summary.RoutedCount != int64(len(testCases)) {
		t.Errorf("expected RoutedCount %d, got %d", len(testCases), result.Summary.RoutedCount)
	}
	if result.Summary.CounterRouted != int64(len(testCases)) {
		t.Errorf("expected CounterRouted %d, got %d", len(testCases), result.Summary.CounterRouted)
	}

	for _, testCase := range testCases {
		key := fmt.Sprintf("%s:%d", testCase.Hostname, testCase.BreakfixID)
		records := result.Summary.RoutedRecords[key]
		if len(records) != 1 {
			t.Fatalf("expected 1 routed record for %s, got %d", key, len(records))
		}
		got := *records[0]
		got.HistoryEventID = 0
		if got != testCase.Want {
			t.Errorf("%s: got %+v, want %+v", key, got, testCase.Want)
		}
	}
}

func TestComputeRoutedDecisions(t *testing.T) {
	currentTime := time.Now()
	testCases := []struct {
		Name           string
		HistoryEvents  []*history.NodeHistory
		ExpectedResult *NodeRoutedSummary
		LastReportedAt time.Time
	}{
		{
			Name: "Simple fully automated path",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 1,
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:1": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
				RoutedCount:   1,
				CounterRouted: 1,
			},
		},
		{
			Name: "Fully automated path with validation",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 1,
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:1": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
				RoutedCount:   1,
				CounterRouted: 1,
			},
		},
		{
			Name: "Operator -> Provider -> Production",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 2,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
					Tags: map[string]string{
						"status": "OPEN",
					},
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(2 * time.Hour),
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(3 * time.Hour),
					Tags: map[string]string{
						"status": "OPEN",
					},
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(4 * time.Hour),
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(5 * time.Hour),
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(6 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(6 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(7 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:2": {
						{
							RouteClass:   RouteClassOperator,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to operator correctly",
						},
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to provider correctly",
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
				RoutedCount:   3,
				CounterRouted: 3,
			},
		},
		{
			Name: "Operator -> Production",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 3,
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(1 * time.Hour),
					Tags: map[string]string{
						"status": "OPEN",
					},
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(2 * time.Hour),
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(4 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:3": {
						{
							RouteClass:   RouteClassOperator,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to operator correctly",
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
				RoutedCount:   2,
				CounterRouted: 2,
			},
		},
		{
			Name: "Engineer -> Production",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 4,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(2 * time.Hour),
					Tags: map[string]string{
						"status": "CLOSED",
					},
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(4 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:4": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "Automation failed",
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
				RoutedCount:   1,
				ErrorCount:    1,
				CounterRouted: 1,
				CounterError:  1,
			},
		},
		{
			Name: "Engineer -> Operator -> Production",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 5,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(4 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(5 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   2,
				ErrorCount:    1,
				CounterRouted: 2,
				CounterError:  1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:5": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "Automation failed",
						},
						{
							RouteClass:   RouteClassOperator,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to operator correctly",
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
			},
		},
		{
			Name: "Provider -> Engineer -> Provider",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 51,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   2,
				ErrorCount:    1,
				CounterRouted: 2,
				CounterError:  1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:51": {
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultIncorrectly, // fauiled because the node was not retuned to production after being sent back from provider
							Comment:      "Routed to provider incorrectly",
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "Automation failed",
						},
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Waiting for provider to fix the node",
						},
					},
				},
			},
		},
		{
			Name: "Provider -> Operator -> Provider",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 52,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_OPERATOR,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(4 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(5 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   3,
				ErrorCount:    0,
				CounterRouted: 3,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:52": {
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to provider correctly",
						},
						{
							RouteClass:   RouteClassOperator,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to operator correctly",
						},
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Waiting for provider to fix the node",
						},
					},
				},
			},
		},
		{
			Name: "Quarantine still active does not produce no_decision",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-15 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 101,
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(-14 * time.Hour),
				},
				{
					EventType:  history.QUARANTINE,
					OccurredAt: currentTime.Add(-13 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   1,
				CounterRouted: 1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:101": {
						{
							RouteClass:   RouteClassQuarantine,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Node held in quarantine",
						},
					},
				},
			},
		},
		{
			Name: "No decision record",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-15 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 6,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   1,
				CounterNoDecision: 1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:6": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "No terminate event detected within the timeout window",
						},
					},
				},
			},
		},
		{
			Name: "No decision record. already reported in previous query window",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-15 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 6,
				},
			},
			LastReportedAt: currentTime.Add(-1 * time.Hour), // already reported in previous query window
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   1,
				CounterNoDecision: 0,
			},
		},
		{
			Name: "No initial event but terminate event detected. Ignored.",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 7,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   0,
				CounterRouted: 0,
				RoutedRecords: map[string][]*RoutedRecord{},
			},
		},
		{
			Name: "Repeated initial events",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 8,
				},
				{
					EventType:  history.DIAGNOSED,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   1,
				CounterRouted: 1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:8": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
						},
					},
				},
			},
		},
		{
			Name: "Decision made outside the timeout window with initial event",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-13 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   0,
				CounterNoDecision: 0, // no decision event should be already reported in previous query window
				RoutedRecords:     map[string][]*RoutedRecord{},
			},
			LastReportedAt: currentTime,
		},
		{
			Name: "Decision made outside the timeout window with initial event inside reporting window",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-13 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   1,
				CounterNoDecision: 1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:9": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "No terminate event detected within the timeout window",
						},
					},
				},
			},
			LastReportedAt: currentTime.Add(-14 * time.Hour),
		},
		{
			Name: "Decision made outside the timeout window and initial event outside reporting window",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(4 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   0,
				CounterNoDecision: 0,
			},
			LastReportedAt: currentTime.Add(11 * time.Hour),
		},
		{
			Name: "No decision made but still inside the timeout window",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   0,
				CounterNoDecision: 0,
			},
			LastReportedAt: currentTime,
		},
		{
			Name: "Terminate event outside timeout window should not be reported as no decision",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime.Add(-2 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(-1 * time.Hour),
					Hostname:   "test-node",
					BreakfixID: 9,
				},
			},
			ExpectedResult: &NodeRoutedSummary{
				NoDecisionCount:   0,
				CounterNoDecision: 0, // terminate event should not be reported as no decision even it is outside the timeout window
				RoutedCount:       1,
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:9": {
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Waiting for provider to fix the node",
							OccurredAt:   currentTime.Add(-15 * time.Hour),
						},
					},
				},
			},
			LastReportedAt: currentTime,
		},
		{
			Name: "New routed records after the last reported time",
			HistoryEvents: []*history.NodeHistory{
				{
					EventType:  history.ENTERED_BREAKFIX,
					OccurredAt: currentTime,
					Hostname:   "test-node",
					BreakfixID: 10,
				},
				{
					EventType:  history.ASSIGNED_TO_ENGINEER,
					OccurredAt: currentTime.Add(1 * time.Hour),
				},
				{
					EventType:  history.ASSIGNED_TO_PROVIDER,
					OccurredAt: currentTime.Add(2 * time.Hour),
				},
				{
					EventType:  history.VALIDATION,
					OccurredAt: currentTime.Add(3 * time.Hour),
				},
				{
					EventType:  history.EXITED_BREAKFIX,
					OccurredAt: currentTime.Add(4 * time.Hour),
				},
			},
			LastReportedAt: currentTime.Add(2 * time.Hour),
			ExpectedResult: &NodeRoutedSummary{
				RoutedCount:   2, // ASSIGNED_TO_PROVIDER + EXITED_BREAKFIX
				ErrorCount:    1, // ASSIGNED_TO_ENGINEER
				CounterRouted: 1, // EXITED_BREAKFIX after the last reported time
				RoutedRecords: map[string][]*RoutedRecord{
					"test-node:10": {
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultIncorrectly,
							Comment:      "Automation failed",
							OccurredAt:   currentTime.Add(1 * time.Hour),
						},
						{
							RouteClass:   RouteClassProvider,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Routed to provider correctly",
							OccurredAt:   currentTime.Add(2 * time.Hour),
						},
						{
							RouteClass:   RouteClassAutomation,
							RoutedResult: RouteResultCorrectly,
							Comment:      "Exited breakfix correctly",
							OccurredAt:   currentTime.Add(4 * time.Hour),
						},
					},
				},
			},
		},
	}

	mod := &Module{
		cfg: &ModuleConfig{
			NodeRoutedConfig: NodeRoutedConfig{
				TimeoutHours: 12,
			},
		},
	}
	mod.cfg.InitDefaults()

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			summary := &NodeRoutedSummary{
				ClusterID:     testCase.HistoryEvents[0].ClusterID,
				RoutedRecords: make(map[string][]*RoutedRecord),
				StartTime:     currentTime.UTC(),
				EndTime:       currentTime.UTC().Add(12 * time.Hour),
			}
			err := mod.computeRoutedDecisions(testCase.HistoryEvents[0].BreakfixID, testCase.HistoryEvents, summary, testCase.LastReportedAt)
			if err != nil {
				t.Errorf("expected no error, got %v", err)
			}

			// Compare the summary results
			if summary.RoutedCount != testCase.ExpectedResult.RoutedCount {
				t.Errorf("expected RoutedCount %v, got %v", testCase.ExpectedResult.RoutedCount, summary.RoutedCount)
			}
			if summary.ErrorCount != testCase.ExpectedResult.ErrorCount {
				t.Errorf("expected ErrorCount %v, got %v", testCase.ExpectedResult.ErrorCount, summary.ErrorCount)
			}
			if summary.NoDecisionCount != testCase.ExpectedResult.NoDecisionCount {
				t.Errorf("expected NoDecisionCount %v, got %v", testCase.ExpectedResult.NoDecisionCount, summary.NoDecisionCount)
			}

			// Compare the new routed records counters
			if summary.CounterRouted != testCase.ExpectedResult.CounterRouted {
				t.Errorf("expected CounterRouted %v, got %v", testCase.ExpectedResult.CounterRouted, summary.CounterRouted)
			}
			if summary.CounterError != testCase.ExpectedResult.CounterError {
				t.Errorf("expected CounterError %v, got %v", testCase.ExpectedResult.CounterError, summary.CounterError)
			}
			if summary.CounterNoDecision != testCase.ExpectedResult.CounterNoDecision {
				t.Errorf("expected CounterNoDecision %v, got %v", testCase.ExpectedResult.CounterNoDecision, summary.CounterNoDecision)
			}

			// Compare the routed records
			if len(summary.RoutedRecords) != len(testCase.ExpectedResult.RoutedRecords) {
				t.Errorf("expected %v records, got %v", len(testCase.ExpectedResult.RoutedRecords), len(summary.RoutedRecords))
			}
			for key, records := range summary.RoutedRecords {
				if len(records) != len(testCase.ExpectedResult.RoutedRecords[key]) {
					t.Fatalf("expected %v RoutedRecords for key %s, got %v", len(testCase.ExpectedResult.RoutedRecords[key]), key, len(records))
				}
				for i, record := range records {
					if record.RoutedResult != testCase.ExpectedResult.RoutedRecords[key][i].RoutedResult {
						t.Errorf("%v: expected %v, got %v", record.RouteClass, testCase.ExpectedResult.RoutedRecords[key][i].RoutedResult, record.RoutedResult)
					}

					if record.Comment != testCase.ExpectedResult.RoutedRecords[key][i].Comment {
						t.Errorf("%v: expected %v, got %v", record.RouteClass, testCase.ExpectedResult.RoutedRecords[key][i].Comment, record.Comment)
					}
				}
			}
		})
	}
}

func TestIsTerminateEvent(t *testing.T) {
	testCases := []struct {
		Name           string
		Event          *history.NodeHistory
		ExpectedResult bool
	}{
		{
			Name: "Assigned to provider with open ticket",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"status": "OPEN",
				},
			},
			ExpectedResult: true,
		},
		{
			Name: "Assigned to provider with closed ticket",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"status": "CLOSED",
				},
			},
			ExpectedResult: false,
		},
		{
			Name: "Assigned to provider with resolved ticket",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"status":   "CLOSED",
					"resolved": "true",
				},
			},
			ExpectedResult: false,
		},
		{
			Name: "Provider ticket resolved in other status",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"status":   "CUSTOMER VERIFICATION",
					"resolved": "true",
				},
			},
			ExpectedResult: false,
		},
		{
			Name: "Provider ticket not resolved in other status",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"status":   "AWAITING TRIAGE",
					"resolved": "false",
				},
			},
			ExpectedResult: true,
		},
		{
			Name: "Assigned to provider with no tags",
			Event: &history.NodeHistory{
				EventType: history.ASSIGNED_TO_PROVIDER,
			},
			ExpectedResult: true,
		},
		{
			Name: "ENTERED_BREAKFIX",
			Event: &history.NodeHistory{
				EventType: history.ENTERED_BREAKFIX,
			},
			ExpectedResult: false,
		},
		{
			Name: "DIAGNOSED",
			Event: &history.NodeHistory{
				EventType: history.DIAGNOSED,
			},
			ExpectedResult: false,
		},
		{
			Name: "VALIDATION",
			Event: &history.NodeHistory{
				EventType: history.VALIDATION,
			},
			ExpectedResult: false,
		},
		{
			Name: "REPAIR",
			Event: &history.NodeHistory{
				EventType: history.REPAIR,
			},
			ExpectedResult: false,
		},
		{
			Name: "QUARANTINE",
			Event: &history.NodeHistory{
				EventType: history.QUARANTINE,
			},
			ExpectedResult: true,
		},
		{
			Name: "EXITED_BREAKFIX",
			Event: &history.NodeHistory{
				EventType: history.EXITED_BREAKFIX,
			},
			ExpectedResult: true,
		},
	}

	mod := &Module{
		cfg: &ModuleConfig{},
	}
	mod.cfg.InitDefaults()

	for _, testCase := range testCases {
		t.Run(testCase.Name, func(t *testing.T) {
			result := IsTerminateEvent(testCase.Event, mod.cfg.NodeRoutedConfig)
			if result != testCase.ExpectedResult {
				t.Errorf("event %v expected %v result %v", testCase.Event, testCase.ExpectedResult, result)
			}
		})
	}
}
