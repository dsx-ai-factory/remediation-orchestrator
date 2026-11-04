// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results_test

import (
	"errors"
	"math"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser/factory"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestStore_ReportExecutionReads(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	s := results.NewStore(pool, nil)
	tenantA, tenantB := uuid.New(), uuid.New()
	timestamp := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	storeSummary := func(t *testing.T, tenantID uuid.UUID, runID string, at time.Time) {
		t.Helper()
		ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantID.String())
		_, err := s.StoreResult(ctx, &parser.ParsedResult{Summary: &parser.ParsedSummary{
			RunID: runID, TestTimestamp: at, SchemaVersion: "2.1.0",
			TestType: parser.TestTypeSNST, OverallPassed: true, ResultPath: "s3://report-fixtures/result.json",
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	seed := func(t *testing.T, tenantID uuid.UUID, prefix string) {
		t.Helper()
		ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantID.String())
		for index, run := range []string{"old", "new"} {
			if err := screentest.Insert(ctx, pool, &screentest.ScreenTestRun{
				WorkflowID: "same-workflow", RunID: run,
				ScriptName: "test.star", EntrypointName: "main",
				NodeSelection: &screentest.NodeSelectionConfig{}, MaxParallelTests: 1,
				CreatedAt: timestamp, UpdatedAt: timestamp,
			}); err != nil {
				t.Fatal(err)
			}
			phaseWorkflow := prefix + run + "-phase"
			if _, err := screentest.InsertPhaseRun(ctx, pool, screentest.InsertPhaseRunArgs{
				ScreenTestRunID: run, WorkflowID: phaseWorkflow, RunID: phaseWorkflow,
				PhaseNumber: 1, StartedAt: timestamp, Input: []byte("{}"),
			}); err != nil {
				t.Fatal(err)
			}
			for _, kind := range []string{"structured", "history", "both"} {
				child := prefix + run + "-" + kind
				groupID := prefix + run + "-group-" + kind
				at := timestamp
				if kind == "both" {
					at = at.Add(-time.Minute)
				}
				storeSummary(t, tenantID, child, at)
				if kind != "history" {
					if _, err := screentest.InsertNodeGroupRunsBatch(ctx, pool, screentest.InsertNodeGroupRunsBatchArgs{
						PhaseRunID: phaseWorkflow,
						Rows: []screentest.NodeGroupRunRow{{
							WorkflowID: "child", RunID: child, GroupID: groupID,
							Status: screentest.ScreenTestRunStatusCompleted, TestStatus: screentest.HostStatusPassed,
						}},
					}); err != nil {
						t.Fatal(err)
					}
				}
				if kind != "structured" {
					number, name := 1, "Recorded phase"
					// The newer attempt is still running while its children have finished.
					state := history.EventTypePassed
					if run == "new" {
						state = history.EventTypeRunning
					}
					parent := &history.ScreenTestHistory{OccurredAt: timestamp, OrchestrationID: int64(index + 1), TestKind: "test", EventType: state, WorkflowID: "same-workflow", RunID: run}
					group := &history.ScreenTestHistory{OccurredAt: timestamp, OrchestrationID: int64(index + 1), PhaseNumber: &number, PhaseName: &name, GroupID: &groupID, TestKind: "test", EventType: history.EventTypePassed, WorkflowID: "child", RunID: child}
					for _, event := range []*history.ScreenTestHistory{parent, group, group} {
						if writeErr := history.Insert(ctx, pool, event); writeErr != nil {
							t.Fatal(writeErr)
						}
					}
				}
			}
		}
	}
	seed(t, tenantA, "")
	seed(t, tenantB, "foreign-")
	// A foreign membership must not select a same-tenant, otherwise unassociated summary.
	for _, kind := range []string{"structured", "history", "both"} {
		storeSummary(t, tenantA, "foreign-new-"+kind, timestamp)
	}
	for _, tc := range []struct {
		name     string
		tenant   uuid.UUID
		workflow string
		run      string
		want     []string
		wantErr  error
	}{
		{"new excludes old and foreign", tenantA, "same-workflow", "new", []string{"new-both", "new-structured", "new-history"}, nil},
		{"old remains available", tenantA, "same-workflow", "old", []string{"old-both", "old-structured", "old-history"}, nil},
		{"other tenant", tenantB, "same-workflow", "new", []string{"foreign-new-both", "foreign-new-structured", "foreign-new-history"}, nil},
		{"wrong workflow", tenantA, "another-workflow", "new", nil, nil},
		{"missing run", tenantA, "same-workflow", "missing", nil, nil},
		{"empty run", tenantA, "same-workflow", "", nil, results.ErrInvalidInput},
		{"empty workflow", tenantA, "", "new", nil, results.ErrInvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.GetSummariesForExecution(tenantcontext.WithTenantUUIDInContext(t.Context(), tc.tenant.String()), tc.workflow, tc.run)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error=%v, want %v", err, tc.wantErr)
			}
			var names []string
			for _, summary := range got {
				names = append(names, summary.RunID)
			}
			if !reflect.DeepEqual(names, tc.want) {
				t.Fatalf("sources=%v, want %v", names, tc.want)
			}
		})
	}

	t.Run("nested writer order", func(t *testing.T) {
		ctx := t.Context()

		const document = `{
            "schema_version":"2.1.0","test_id":"10000000-0000-4000-8000-000000000001","test_type":"SNST",
            "timestamp":"2000-01-01T00:00:00Z",
            "result_summary":{"overall_status":"FAIL","should_retry":false,"hosts_passed":0,"hosts_failed":1,"hosts_excluded":0},
            "execution_summary":{"hosts_targeted":1,"hosts_tested":1},
            "environment":{"hosts":[{"hostname":"node-01"}]},
            "results":{"tests":[
                {"test_name":"z","status":"PASS","subtests":[
                    {"test_name":"same","status":"FAIL","message":"second"},
                    {"test_name":"same","status":"FAIL","message":"third"}
                ]},
                {"test_name":"a","status":"PASS"}
            ]}
        }`
		parsed, err := factory.Parse(ctx, []byte(document), "ordered-report")
		if err != nil {
			t.Fatal(err)
		}
		parsed.Summary.ResultPath = "s3://report-fixtures/ordered.json"
		id, err := s.StoreResult(ctx, parsed)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.GetResults(ctx, []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		position := make(map[int64]int)
		var order []string
		for i, row := range rows[id] {
			position[row.ID] = i
			order = append(order, row.TestName+":"+row.Status)
		}
		if !reflect.DeepEqual(order, []string{"z:PASSED", "same:FAILED", "same:FAILED", "a:PASSED"}) {
			t.Fatalf("ordered=%v", order)
		}
		failures, err := s.GetFailuresBySummaryID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		// Each failure belongs to the result at its document position.
		var owners []string
		for _, failure := range failures {
			owners = append(owners, strconv.Itoa(position[failure.ResultID])+":"+failure.ErrorMessage)
		}
		if !reflect.DeepEqual(owners, []string{"1:second", "2:third"}) {
			t.Fatalf("failures=%v", owners)
		}
	})
	t.Run("recorded metric order and tenant isolation", func(t *testing.T) {
		ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA.String())
		parsed, err := factory.Parse(ctx, []byte(`{
            "schema_version":"2.1.0","test_id":"10000000-0000-4000-8000-000000000002","test_type":"SNST",
            "timestamp":"2000-01-01T00:00:00Z",
            "result_summary":{"overall_status":"FAIL","should_retry":false,"hosts_passed":0,"hosts_failed":1,"hosts_excluded":0},
            "execution_summary":{"hosts_targeted":1,"hosts_tested":1},
            "environment":{"hosts":[{"hostname":"node-01"}]},
            "results":{"tests":[{"test_name":"metrics","status":"FAIL","metrics":[
                {"name":"rate","unit":"count","value":9,"pass_criteria":{"min":10}},
                {"name":"rate","unit":"count","value":11,"pass_criteria":{"min":10}},
                {"name":"rate","unit":"count","value":1}],
                "per_host_results":[
                    {"hostname":"node-01.example","status":"FAIL","metrics":[{"name":"rate","unit":"count","value":2,"pass_criteria":{"min":3}}]},
                    {"hostname":"node-01.other","status":"PASS","metrics":[{"name":"rate","unit":"count","value":4,"pass_criteria":{"min":3}}]}
                ]}]}
        }`), "metric-order")
		if err != nil {
			t.Fatal(err)
		}
		parsed.Summary.ResultPath = "s3://report-fixtures/metrics.json"
		id, err := s.StoreResult(ctx, parsed)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := s.GetResults(ctx, []int64{id})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows[id]) != 1 {
			t.Fatalf("results=%+v", rows)
		}
		pass, fail := true, false
		for _, tc := range []struct {
			name    string
			tenant  uuid.UUID
			summary int64
			want    map[int64][]*bool
		}{
			{"same names retain positions and null", tenantA, id, map[int64][]*bool{rows[id][0].ID: {&fail, &pass, nil, &fail, &pass}}},
			{"foreign tenant", tenantB, id, map[int64][]*bool{}},
			{"absent summary", tenantA, math.MaxInt64, map[int64][]*bool{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.GetMetricOutcomes(tenantcontext.WithTenantUUIDInContext(t.Context(), tc.tenant.String()), tc.summary)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("outcomes=%v, want %v", got, tc.want)
				}
			})
		}
	})
}
