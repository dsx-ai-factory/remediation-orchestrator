// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

func TestJiraPollerBatches(t *testing.T) {
	for _, count := range []int{0, 1, 50, 51, 123} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			w := workertest.NewRecordingWorker()
			ss := signalstore.New(&signalstore.ModuleConfig{}, w, nil, nil, "")
			m := &Module{}
			m.registerWorkItemCaseJQLPoller(w, ss, 5*time.Minute)
			reg := m.caseJQLPollerReg
			if reg.WorkflowName != "jira/workitem.case_jql_poller" || reg.ScheduleID != "schedule_jira/workitem.case_jql_poller" || reg.PollingInterval != 5*time.Minute {
				t.Fatalf("changed poller registration: %+v", reg)
			}
			rows := make([]signalstore.Signal, count)
			for i := range rows {
				rows[i] = signalstore.Signal{
					ID: uuid.New(), WorkflowID: fmt.Sprintf("waiter-%d", i), RunID: fmt.Sprintf("run-%d", i),
					Metadata: map[string]any{"connection_name": "example", "work_item_key": fmt.Sprintf("TEST-%d", i), "work_item_id": strconv.Itoa(i), "jql": "status = Done"},
				}
				env.OnSignalExternalWorkflow("default-test-namespace", rows[i].WorkflowID, rows[i].RunID, rows[i].ID.String(), "status = Done").Return(nil).Once()
			}
			env.RegisterActivityWithOptions(func(_ context.Context, args map[string]any) (any, error) {
				kinds := args["Kinds"].([]any)
				if len(kinds) != 2 || kinds[0] != "jira/workitem.case_jql" || kinds[1] != "workitem.case_jql" {
					return nil, fmt.Errorf("unexpected query kinds: %v", kinds)
				}
				return struct{ Signals []signalstore.Signal }{rows}, nil
			}, activity.RegisterOptions{Name: "signalstore/query_signals"})
			marked := 0
			env.RegisterActivityWithOptions(func(context.Context, signalstore.MarkSignalArgs) (*signalstore.MarkSignalResult, error) {
				marked++
				return &signalstore.MarkSignalResult{}, nil
			}, activity.RegisterOptions{Name: "signalstore/mark_signal"})
			visited := 0
			var sizes []int
			env.RegisterActivityWithOptions(func(_ context.Context, args workItemCaseJQLMatchArgs) (*workItemCaseJQLMatchResult, error) {
				if marked != visited {
					t.Errorf("next batch started with %d marks for %d earlier conditions", marked, visited)
				}
				if len(args.Items) > 50 {
					t.Errorf("matching activity received %d conditions, want at most 50", len(args.Items))
				}
				sizes = append(sizes, len(args.Items))
				result := &workItemCaseJQLMatchResult{}
				for i, item := range args.Items {
					if item.WorkItemKey != fmt.Sprintf("TEST-%d", visited) || item.ConnectionName != "example" || item.JQL != "status = Done" {
						t.Errorf("condition %d = %+v", visited, item)
					}
					visited++
					result.MatchingIndices = append(result.MatchingIndices, i)
					result.MatchValues = append(result.MatchValues, item.JQL)
				}
				return result, nil
			}, activity.RegisterOptions{Name: "jira/workitem.case_jql_match"})
			env.ExecuteWorkflow(w.Workflows[reg.WorkflowName])
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var wantSizes []int
			for remaining := count; remaining > 0; remaining -= 50 {
				wantSizes = append(wantSizes, min(remaining, 50))
			}
			if !slices.Equal(sizes, wantSizes) || visited != count || marked != count {
				t.Fatalf("sizes=%v visited=%d marked=%d; want sizes=%v count=%d", sizes, visited, marked, wantSizes, count)
			}
			env.AssertExpectations(t)
		})
	}
}
