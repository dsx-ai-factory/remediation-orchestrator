// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// serveNodeGroups goes through the module's own route table, so the pattern and
// the workflow ID extraction are the production ones.
func serveNodeGroups(m *Module, target string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

type nodeGroupsBody struct {
	Data []struct {
		ScreenTestRunID string   `json:"screentest_run_id"`
		PhaseNumber     int      `json:"phase_number"`
		PhaseName       string   `json:"phase_name"`
		GroupID         string   `json:"group_id"`
		NodeHostnames   []string `json:"node_hostnames"`
		ChildWorkflowID string   `json:"child_workflow_id"`
		ChildRunID      string   `json:"child_run_id"`
		Status          string   `json:"status"`
		TestStatus      *string  `json:"test_status"`
		Outcome         string   `json:"outcome"`
		Error           *string  `json:"error"`
		ValidatorResult *struct {
			Result        bool              `json:"result"`
			FailedTest    string            `json:"failed_test"`
			FailureReason string            `json:"failure_reason"`
			KnownBadNodes map[string]string `json:"known_bad_nodes"`
		} `json:"validator_result"`
	} `json:"data"`
	TotalCount int  `json:"total_count"`
	HasMore    bool `json:"has_more"`
}

// seedInfraFailedRun builds the shape this endpoint exists for: a run whose
// groups all failed before any test executed, so the results tables stay empty
// and the reason survives only on the node group rows.
func seedInfraFailedRun(t *testing.T, db *pgxpool.Pool, runID string, groups int) {
	t.Helper()
	insertMinimalRun(t, db, runID)
	phaseWorkflowID := "wf-" + runID + "-phase-1"
	insertMinimalPhaseRun(t, db, runID, phaseWorkflowID, "r-"+runID+"-phase-1", 1)

	rows := make([]NodeGroupRunRow, groups)
	for i := range rows {
		rows[i] = NodeGroupRunRow{
			WorkflowID:    fmt.Sprintf("screentest-validation-%s-%d", runID, i),
			RunID:         fmt.Sprintf("child-run-%s-%d", runID, i),
			NodeHostnames: []string{fmt.Sprintf("node-%02d", i)},
			GroupID:       fmt.Sprintf("group%02d", i),
			GroupType:     "individual",
			Status:        ScreenTestRunStatusNotStarted,
			TestStatus:    HostStatusUnknown,
		}
	}
	ids, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: phaseWorkflowID,
		Rows:       rows,
	})
	if err != nil {
		t.Fatalf("insert node group runs: %v", err)
	}

	failure := "validator returned a failure: could not install the readiness binary"
	validatorResult := []byte(`{"result":false,"failure_reason":"could not install the readiness binary","failed_test":"readiness_check_install","known_bad_nodes":{}}`)
	for _, row := range rows {
		// COMPLETED with a FAILED test status is the exact shape that reads as
		// healthy everywhere else: the child workflow finished, it just never
		// got as far as running a test.
		if err := UpdateNodeGroupRun(t.Context(), db, UpdateNodeGroupRunArgs{
			ID:              ids[row.GroupID],
			Status:          ScreenTestRunStatusCompleted,
			TestStatus:      HostStatusFailed,
			Error:           &failure,
			ValidatorResult: validatorResult,
		}); err != nil {
			t.Fatalf("update node group run %s: %v", row.GroupID, err)
		}
	}
}

// nodeGroupOutcome is one seeded group's terminal state. errText is left empty
// for a group that finished cleanly, matching the phase runner, which writes
// the column only when the group recorded an error.
type nodeGroupOutcome struct {
	groupID    string
	status     ScreenTestRunStatus
	testStatus HostStatus
	errText    string
}

// seedRunWithOutcomes builds a single-phase run whose groups end in the given
// states, in the given order, so a test can pin which rows each group_counts
// filter selects.
func seedRunWithOutcomes(t *testing.T, db *pgxpool.Pool, runID string, outcomes []nodeGroupOutcome) {
	t.Helper()
	insertMinimalRun(t, db, runID)
	phaseWorkflowID := "wf-" + runID + "-phase-1"
	insertMinimalPhaseRun(t, db, runID, phaseWorkflowID, "r-"+runID+"-phase-1", 1)

	rows := make([]NodeGroupRunRow, len(outcomes))
	for i, o := range outcomes {
		rows[i] = NodeGroupRunRow{
			WorkflowID:    fmt.Sprintf("screentest-validation-%s-%d", runID, i),
			RunID:         fmt.Sprintf("child-run-%s-%d", runID, i),
			NodeHostnames: []string{fmt.Sprintf("node-%02d", i)},
			GroupID:       o.groupID,
			GroupType:     "individual",
			Status:        ScreenTestRunStatusNotStarted,
			TestStatus:    HostStatusScheduled,
		}
	}
	ids, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: phaseWorkflowID,
		Rows:       rows,
	})
	if err != nil {
		t.Fatalf("insert node group runs: %v", err)
	}

	for _, o := range outcomes {
		args := UpdateNodeGroupRunArgs{
			ID:         ids[o.groupID],
			Status:     o.status,
			TestStatus: o.testStatus,
		}
		if o.errText != "" {
			args.Error = &o.errText
		}
		if err := UpdateNodeGroupRun(t.Context(), db, args); err != nil {
			t.Fatalf("update node group run %s: %v", o.groupID, err)
		}
	}
}

// TestAPINodeGroupsSurfacesInfraFailure is the point of this endpoint. A
// validator that fails during setup writes nothing to the results tables, so
// the node group row is the only record of the reason.
func TestAPINodeGroupsSurfacesInfraFailure(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	seedInfraFailedRun(t, db, "infra-failed", 3)

	m := &Module{logger: slogt.New(t), pool: db}
	rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-infra-failed/node-groups")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp nodeGroupsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if resp.TotalCount != 3 || len(resp.Data) != 3 {
		t.Fatalf("total_count = %d, len(data) = %d, want 3 and 3", resp.TotalCount, len(resp.Data))
	}

	for _, g := range resp.Data {
		if g.Error == nil || *g.Error == "" {
			t.Errorf("group %s: error is empty, want the validator failure", g.GroupID)
		}
		// Raw status says COMPLETED here; outcome is what a caller must read.
		if g.Status != string(ScreenTestRunStatusCompleted) {
			t.Errorf("group %s: status = %q, want COMPLETED", g.GroupID, g.Status)
		}
		if g.Outcome != displayStatusFailed {
			t.Errorf("group %s: outcome = %q, want %q", g.GroupID, g.Outcome, displayStatusFailed)
		}
		if g.ValidatorResult == nil {
			t.Fatalf("group %s: validator_result is null, want it decoded", g.GroupID)
		}
		if g.ValidatorResult.FailedTest != "readiness_check_install" {
			t.Errorf("group %s: failed_test = %q, want readiness_check_install",
				g.GroupID, g.ValidatorResult.FailedTest)
		}
		// The failure names no node, which is why the run reports 0 failed
		// nodes and why the group row is where the reason has to be read.
		if len(g.ValidatorResult.KnownBadNodes) != 0 {
			t.Errorf("group %s: known_bad_nodes = %v, want empty", g.GroupID, g.ValidatorResult.KnownBadNodes)
		}
		if g.ChildWorkflowID == "" || g.ChildRunID == "" {
			t.Errorf("group %s: child_workflow_id=%q child_run_id=%q, both are required to drill down",
				g.GroupID, g.ChildWorkflowID, g.ChildRunID)
		}
		if g.PhaseNumber != 1 || g.PhaseName != "phase-1" {
			t.Errorf("group %s: phase = %d/%q, want 1/phase-1", g.GroupID, g.PhaseNumber, g.PhaseName)
		}
		if g.ScreenTestRunID != "infra-failed" {
			t.Errorf("group %s: screentest_run_id = %q, want infra-failed", g.GroupID, g.ScreenTestRunID)
		}
	}
}

// TestAPINodeGroupsPassedNodes reads the raw JSON because the key must be
// absent, not null or empty, when the validator reported no passed hosts.
func TestAPINodeGroupsPassedNodes(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	insertMinimalRun(t, db, "passed-nodes")
	insertMinimalPhaseRun(t, db, "passed-nodes", "wf-passed-nodes-p1", "r-passed-nodes-p1", 1)

	verdicts := map[string]string{
		"populated": `{"result":false,"known_bad_nodes":{"node-b":"bad"},"passed_nodes":["node-c","node-a"]}`,
		"legacy":    `{"result":false,"known_bad_nodes":{}}`,
		"null":      `{"result":false,"passed_nodes":null}`,
		"empty":     `{"result":false,"passed_nodes":[]}`,
	}
	rows := make([]NodeGroupRunRow, 0, len(verdicts))
	for groupID := range verdicts {
		rows = append(rows, NodeGroupRunRow{
			WorkflowID: "wf-child-" + groupID, RunID: "r-child-" + groupID,
			NodeHostnames: []string{"node-a", "node-b", "node-c"}, GroupID: groupID, GroupType: "individual",
			Status: ScreenTestRunStatusNotStarted, TestStatus: HostStatusUnknown,
		})
	}
	ids, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{PhaseRunID: "wf-passed-nodes-p1", Rows: rows})
	if err != nil {
		t.Fatalf("insert node group runs: %v", err)
	}
	failure := "validator returned a failure"
	for groupID, verdict := range verdicts {
		if err := UpdateNodeGroupRun(t.Context(), db, UpdateNodeGroupRunArgs{
			ID: ids[groupID], Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusFailed,
			Error: &failure, ValidatorResult: []byte(verdict),
		}); err != nil {
			t.Fatalf("update node group run %s: %v", groupID, err)
		}
	}

	m := &Module{logger: slogt.New(t), pool: db}
	rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-passed-nodes/node-groups")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var resp struct {
		Data []struct {
			GroupID         string                     `json:"group_id"`
			ValidatorResult map[string]json.RawMessage `json:"validator_result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}
	if len(resp.Data) != len(verdicts) {
		t.Fatalf("len(data) = %d, want %d", len(resp.Data), len(verdicts))
	}
	for _, g := range resp.Data {
		raw, present := g.ValidatorResult["passed_nodes"]
		if g.GroupID != "populated" {
			if present {
				t.Errorf("group %s: passed_nodes = %s, want the key omitted", g.GroupID, raw)
			}
			continue
		}
		// Validator order, not sorted.
		if string(raw) != `["node-c","node-a"]` {
			t.Errorf("group populated: passed_nodes = %s, want [\"node-c\",\"node-a\"]", raw)
		}
	}
}

// TestAPINodeGroupsOutcomeForUnfinishedGroup covers a group that never reached
// a validator: error and validator_result are both absent, and only the
// non-terminal outcome reveals that nothing ran.
func TestAPINodeGroupsOutcomeForUnfinishedGroup(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	insertMinimalRun(t, db, "never-started")
	insertMinimalPhaseRun(t, db, "never-started", "wf-never-started-p1", "r-never-started-p1", 1)
	if _, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: "wf-never-started-p1",
		Rows: []NodeGroupRunRow{{
			WorkflowID: "wf-child", RunID: "r-child",
			NodeHostnames: []string{"node-00"}, GroupID: "g0", GroupType: "individual",
			Status: ScreenTestRunStatusNotStarted, TestStatus: HostStatusUnknown,
		}},
	}); err != nil {
		t.Fatalf("insert node group runs: %v", err)
	}

	m := &Module{logger: slogt.New(t), pool: db}
	rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-never-started/node-groups")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp nodeGroupsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if len(resp.Data) != 1 {
		t.Fatalf("len(data) = %d, want 1", len(resp.Data))
	}
	g := resp.Data[0]
	if g.Error != nil {
		t.Errorf("error = %q, want null for a group that never ran", *g.Error)
	}
	if g.ValidatorResult != nil {
		t.Errorf("validator_result = %+v, want null for a group that never ran", g.ValidatorResult)
	}
	if g.Outcome != displayStatusQueuing {
		t.Errorf("outcome = %q, want %q", g.Outcome, displayStatusQueuing)
	}
}

func TestAPINodeGroupsRequestHandling(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	seedInfraFailedRun(t, db, "req-handling", 4)
	// A second phase, so the phase_number filter has something to exclude.
	insertMinimalPhaseRun(t, db, "req-handling", "wf-req-handling-p2", "r-req-handling-p2", 2)
	if _, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
		PhaseRunID: "wf-req-handling-p2",
		Rows: []NodeGroupRunRow{{
			WorkflowID: "wf-p2-child", RunID: "r-p2-child",
			NodeHostnames: []string{"node-99"}, GroupID: "p2g0", GroupType: "individual",
			Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusPassed,
		}},
	}); err != nil {
		t.Fatalf("insert phase 2 node group: %v", err)
	}

	m := &Module{logger: slogt.New(t), pool: db}

	t.Run("unknown workflow returns 404", func(t *testing.T) {
		rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-does-not-exist/node-groups")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("unknown query param returns 400", func(t *testing.T) {
		rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-req-handling/node-groups?nope=1")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body %q)", rec.Code, rec.Body.String())
		}
	})

	t.Run("phase_number filters to one phase", func(t *testing.T) {
		rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-req-handling/node-groups?phase_number=2")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var resp nodeGroupsBody
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v", err)
		}
		if resp.TotalCount != 1 || len(resp.Data) != 1 {
			t.Fatalf("total_count = %d, len(data) = %d, want 1 and 1", resp.TotalCount, len(resp.Data))
		}
		if resp.Data[0].PhaseNumber != 2 {
			t.Errorf("phase_number = %d, want 2", resp.Data[0].PhaseNumber)
		}
		if resp.Data[0].Outcome != displayStatusPassed {
			t.Errorf("outcome = %q, want %q", resp.Data[0].Outcome, displayStatusPassed)
		}
	})

	t.Run("paging reports the full count and has_more", func(t *testing.T) {
		rec := serveNodeGroups(m, "/api/v1/screen-test/runs/wf-req-handling/node-groups?page=1&page_size=2")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		var resp nodeGroupsBody
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decoding response: %v", err)
		}
		if len(resp.Data) != 2 {
			t.Fatalf("len(data) = %d, want 2", len(resp.Data))
		}
		if resp.TotalCount != 5 {
			t.Errorf("total_count = %d, want 5 (4 in phase 1, 1 in phase 2)", resp.TotalCount)
		}
		if !resp.HasMore {
			t.Error("has_more = false, want true")
		}
	})
}

// TestAPIRunsGroupCounts covers the distinction the list response has to draw:
// a run that broke reports the same zero node counts as one that simply
// produced nothing.
func TestAPIRunsGroupCounts(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)
	seedInfraFailedRun(t, db, "counts-broken", 3)
	// The orchestrator writes 0 here rather than leaving these null.
	zero := 0
	if err := UpdateScreentestRun(t.Context(), db, UpdateScreentestRunArgs{
		RunID:           "counts-broken",
		PassedNodeCount: &zero,
		FailedNodeCount: &zero,
	}); err != nil {
		t.Fatalf("seed node counts: %v", err)
	}
	insertMinimalRun(t, db, "counts-nogroups")

	m := &Module{logger: slogt.New(t), pool: db}
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs?page_size=250", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Data []struct {
			RunID           string `json:"run_id"`
			PassedNodeCount *int   `json:"passed_node_count"`
			FailedNodeCount *int   `json:"failed_node_count"`
			GroupCounts     *struct {
				Total      int    `json:"total"`
				Failed     int    `json:"failed"`
				Canceled   int    `json:"canceled"`
				FirstError string `json:"first_error"`
			} `json:"group_counts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}

	byRunID := map[string]int{}
	for i, row := range resp.Data {
		byRunID[row.RunID] = i
	}

	brokenIdx, ok := byRunID["counts-broken"]
	if !ok {
		t.Fatalf("run counts-broken missing from response")
	}
	broken := resp.Data[brokenIdx]
	if broken.GroupCounts == nil {
		t.Fatalf("counts-broken: group_counts is null, want the failure counts")
	}
	if broken.GroupCounts.Total != 3 || broken.GroupCounts.Failed != 3 {
		t.Errorf("counts-broken: group_counts = %d/%d, want 3 total and 3 failed",
			broken.GroupCounts.Total, broken.GroupCounts.Failed)
	}
	if broken.GroupCounts.FirstError == "" {
		t.Error("counts-broken: first_error is empty, want the triage hint")
	}
	// A broken run and one that produced nothing both read 0/0, which is why
	// group_counts exists. Assert the values, not just "not non-zero": a null
	// would pass the weaker check without testing anything.
	if broken.PassedNodeCount == nil || broken.FailedNodeCount == nil {
		t.Fatalf("counts-broken: node counts are null, want the 0/0 the orchestrator records")
	}
	if *broken.PassedNodeCount != 0 || *broken.FailedNodeCount != 0 {
		t.Errorf("counts-broken: node counts = %d/%d, want 0/0 — the premise of group_counts",
			*broken.PassedNodeCount, *broken.FailedNodeCount)
	}

	noGroupsIdx, ok := byRunID["counts-nogroups"]
	if !ok {
		t.Fatalf("run counts-nogroups missing from response")
	}
	// Absent, not zero: "no group was ever recorded" must stay distinct from
	// "groups ran and none failed".
	if gc := resp.Data[noGroupsIdx].GroupCounts; gc != nil {
		t.Errorf("counts-nogroups: group_counts = %+v, want null", gc)
	}
}

// TestGetNodeGroupRunsByWorkflowIDValidation covers the store guards that the
// handler cannot reach.
func TestGetNodeGroupRunsByWorkflowIDValidation(t *testing.T) {
	t.Run("nil db", func(t *testing.T) {
		_, err := GetNodeGroupRunsByWorkflowID(t.Context(), nil, GetNodeGroupRunsByWorkflowIDArgs{WorkflowID: "wf"})
		if err == nil {
			t.Fatal("expected an error for a nil db")
		}
	})

	t.Run("blank workflow ID", func(t *testing.T) {
		db := dbtest.NewMaestroTestDB(t)
		_, err := GetNodeGroupRunsByWorkflowID(t.Context(), db, GetNodeGroupRunsByWorkflowIDArgs{WorkflowID: "   "})
		if err == nil {
			t.Fatal("expected an error for a blank workflow ID")
		}
	})
}

// TestAPIRunsGroupCountsSeparatesCanceled pins the split between failed and
// canceled: the cancel path records an error of its own, so a bare "has an
// error" predicate would count cancels as failures.
func TestAPIRunsGroupCountsSeparatesCanceled(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)

	const cancelErr = "validation canceled: canceled by operator"
	// Different errors, and the earlier one runs past the preview length, so
	// first_error pins the cancel filter, the ordering and the truncation at
	// once. All ASCII, so the byte slice below matches LEFT()'s characters.
	earlyFailErr := "validator returned a failure: " + strings.Repeat("readiness probe timed out; ", 10)
	const lateFailErr = "validator returned a failure: a different group, a different reason"

	// Seeded first, so the canceled group holds the lowest id and would win
	// first_error if it were not filtered out.
	seedRunWithOutcomes(t, db, "counts-mixed", []nodeGroupOutcome{
		{groupID: "g-canceled", status: ScreenTestRunStatusCanceled, testStatus: HostStatusCancelled, errText: cancelErr},
		{groupID: "g-failed-1", status: ScreenTestRunStatusCompleted, testStatus: HostStatusFailed, errText: earlyFailErr},
		{groupID: "g-failed-2", status: ScreenTestRunStatusCompleted, testStatus: HostStatusFailed, errText: lateFailErr},
		{groupID: "g-passed", status: ScreenTestRunStatusCompleted, testStatus: HostStatusPassed},
	})

	m := &Module{logger: slogt.New(t), pool: db}
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/runs?page_size=250", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp struct {
		Data []struct {
			RunID       string `json:"run_id"`
			GroupCounts *struct {
				Total      int    `json:"total"`
				Failed     int    `json:"failed"`
				Canceled   int    `json:"canceled"`
				FirstError string `json:"first_error"`
			} `json:"group_counts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v (body %q)", err, rec.Body.String())
	}

	var gc *struct {
		Total      int    `json:"total"`
		Failed     int    `json:"failed"`
		Canceled   int    `json:"canceled"`
		FirstError string `json:"first_error"`
	}
	for _, row := range resp.Data {
		if row.RunID == "counts-mixed" {
			gc = row.GroupCounts
		}
	}
	if gc == nil {
		t.Fatalf("run counts-mixed missing group_counts (body %q)", rec.Body.String())
	}

	if gc.Total != 4 {
		t.Errorf("total = %d, want 4 (every group row, whatever its outcome)", gc.Total)
	}
	if gc.Failed != 2 {
		t.Errorf("failed = %d, want 2 — the canceled and passed groups must not count", gc.Failed)
	}
	if gc.Canceled != 1 {
		t.Errorf("canceled = %d, want 1", gc.Canceled)
	}
	wantFirstError := earlyFailErr[:runGroupErrorPreviewLen]
	if gc.FirstError != wantFirstError {
		t.Errorf("first_error = %q (len %d), want the earliest failed group's error truncated to %d: %q",
			gc.FirstError, len(gc.FirstError), runGroupErrorPreviewLen, wantFirstError)
	}
}

// TestAPINodeGroupsReturnsEveryAttempt covers why this endpoint scopes by
// workflow ID rather than run ID: a re-run keeps the workflow ID and gets a
// fresh run ID, and every attempt has to come back so a caller can partition
// them by screentest_run_id.
func TestAPINodeGroupsReturnsEveryAttempt(t *testing.T) {
	db := dbtest.NewMaestroTestDB(t)

	const workflowID = "wf-reattempted"
	for _, runID := range []string{"attempt-1", "attempt-2"} {
		if err := Insert(t.Context(), db, &ScreenTestRun{
			WorkflowID:    workflowID,
			RunID:         runID,
			NodeSelection: &NodeSelectionConfig{ExplicitNodes: []string{"node-00"}},
			RequestedBy:   "test-user",
		}); err != nil {
			t.Fatalf("insert run %s: %v", runID, err)
		}
		phaseWorkflowID := "wf-" + runID + "-phase-1"
		insertMinimalPhaseRun(t, db, runID, phaseWorkflowID, "r-"+runID+"-phase-1", 1)
		if _, err := InsertNodeGroupRunsBatch(t.Context(), db, InsertNodeGroupRunsBatchArgs{
			PhaseRunID: phaseWorkflowID,
			Rows: []NodeGroupRunRow{{
				WorkflowID: "child-" + runID, RunID: "child-run-" + runID,
				NodeHostnames: []string{"node-00"}, GroupID: "g0", GroupType: "individual",
				Status: ScreenTestRunStatusCompleted, TestStatus: HostStatusPassed,
			}},
		}); err != nil {
			t.Fatalf("insert node group run for %s: %v", runID, err)
		}
	}

	m := &Module{logger: slogt.New(t), pool: db}
	rec := serveNodeGroups(m, "/api/v1/screen-test/runs/"+workflowID+"/node-groups")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	var resp nodeGroupsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if resp.TotalCount != 2 || len(resp.Data) != 2 {
		t.Fatalf("total_count = %d, len(data) = %d, want 2 and 2 — one group per attempt",
			resp.TotalCount, len(resp.Data))
	}
	seen := map[string]bool{}
	for _, g := range resp.Data {
		seen[g.ScreenTestRunID] = true
	}
	if !seen["attempt-1"] || !seen["attempt-2"] {
		t.Errorf("screentest_run_id values = %v, want both attempts represented", seen)
	}
}

// TestOutcomeWireValues pins the literal strings the outcome field puts on
// the wire. TestNodeGroupRunStatus covers the mapping, but compares constant
// to constant, so a rename would move the API contract without failing.
func TestOutcomeWireValues(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{displayStatusPassed, "passed"},
		{displayStatusFailed, "failed"},
		{displayStatusQueuing, "queuing"},
		{displayStatusRunning, "running"},
	} {
		if tc.got != tc.want {
			t.Errorf("outcome constant = %q, want %q — this string is an API contract", tc.got, tc.want)
		}
	}
}
