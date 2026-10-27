// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// Subtests share one pool per dbtest-use-cached-template-and-shared-pool;
// per-activity build/run helpers are scoped to each group because
// getTopologyContext takes a TopologyProvider the other two don't.
func TestRunAnalysisActivities(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	logger := slogt.New(t)
	store := NewRunAnalysisStore(pool)

	// getClassifiedFailures: store-level tests pin the SQL contract; this
	// group pins the activity wrapper + result-shape preservation through
	// the Temporal serialization boundary.
	t.Run("getClassifiedFailures", func(t *testing.T) {
		build := func() *screentestActivities {
			return &screentestActivities{module: &Module{
				pool:             pool,
				logger:           logger,
				config:           &ModuleConfig{},
				runAnalysisStore: store,
			}}
		}

		run := func(t *testing.T, sta *screentestActivities, args getClassifiedFailuresArgs) (*getClassifiedFailuresResult, error) {
			t.Helper()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.RegisterActivity(sta.getClassifiedFailures)
			val, err := env.ExecuteActivity(sta.getClassifiedFailures, args)
			if err != nil {
				return nil, err
			}
			var res getClassifiedFailuresResult
			if err := val.Get(&res); err != nil {
				t.Fatalf("decode: %v", err)
			}
			return &res, nil
		}

		t.Run("returns classified failures end-to-end, agent_running excluded", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "t1", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "node-2"},
				{state: results.ClassificationStateAgentRunning, testName: "t3", errMsg: "e3", hostname: "node-3"},
			})
			got, err := run(t, build(), getClassifiedFailuresArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Failures) != 2 {
				t.Fatalf("len: got %d, want 2 (agent_running excluded)", len(got.Failures))
			}
			if got.Failures[0].Hostname == "" {
				t.Errorf("expected non-empty hostname from screentest_run_results_nodes JOIN")
			}
			// The excluded agent_running row must surface as pending — the
			// retry ratio depends on this wiring, not just the store method.
			if got.Pending != 1 {
				t.Errorf("Pending: got %d, want 1 (the agent_running row)", got.Pending)
			}
		})

		// The exemption keys on the evidence_basis Go derives from this column,
		// so a drop anywhere between the SELECT and the Starlark dict reverts it
		// silently: a failure with no basis is never exempt.
		t.Run("evidence_basis survives the activity boundary", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateRegexMatched, testName: "regex-row", errMsg: "e1", hostname: "node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "agent-row", errMsg: "e2", hostname: "node-2"},
			})
			const reason = "NCCL/NVLink communication test failure"
			if _, err := pool.Exec(t.Context(),
				`UPDATE screentest_test_failures SET normalized_reason = @reason WHERE id = @id`,
				pgx.NamedArgs{"reason": reason, "id": ids[0]}); err != nil {
				t.Fatalf("seed normalized_reason: %v", err)
			}

			got, err := run(t, build(), getClassifiedFailuresArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			byTest := map[string]classifiedFailureItem{}
			for _, f := range got.Failures {
				byTest[f.TestName] = f
			}
			regexRow, ok := byTest["regex-row"]
			if !ok {
				t.Fatal("regex row missing from the activity result")
			}
			if regexRow.EvidenceBasis != evidenceBasisTestNameOnly {
				t.Errorf("evidence_basis = %q, want %q — the exemption keys on this token, not on the reason string", regexRow.EvidenceBasis, evidenceBasisTestNameOnly)
			}
			if agentRow, ok := byTest["agent-row"]; !ok {
				t.Error("agent row missing from the activity result")
			} else {
				if agentRow.EvidenceBasis != evidenceBasisAgent {
					t.Errorf("agent row evidence_basis = %q, want %q", agentRow.EvidenceBasis, evidenceBasisAgent)
				}
			}
		})

		t.Run("invalid summaryID returns InvalidArgument NonRetryable", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			_, err := run(t, build(), getClassifiedFailuresArgs{SummaryID: 0})
			if err == nil {
				t.Fatal("expected error for summaryID=0")
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
			}
			if !appErr.NonRetryable() {
				t.Errorf("expected NonRetryable, got retryable: %v", appErr)
			}
			if appErr.Type() != "InvalidArgument" {
				t.Errorf("Type: got %q, want %q", appErr.Type(), "InvalidArgument")
			}
		})

		t.Run("missing summary returns empty list (no error)", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := run(t, build(), getClassifiedFailuresArgs{SummaryID: 99999})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Failures) != 0 {
				t.Errorf("expected empty list for missing summary, got %d", len(got.Failures))
			}
		})
	})

	// getTopologyContext: validates domain-level aggregation. Topology is a
	// soft hint — empty domain list when rack_naming_pattern is absent;
	// per-hostname pattern misses dropped silently with debug log.
	t.Run("getTopologyContext", func(t *testing.T) {
		build := func(topoProv TopologyProvider) *screentestActivities {
			return &screentestActivities{module: &Module{
				pool:             pool,
				logger:           logger,
				config:           &ModuleConfig{},
				runAnalysisStore: store,
				topologyProvider: topoProv,
			}}
		}
		run := func(t *testing.T, sta *screentestActivities, args getTopologyContextArgs) (*getTopologyContextResult, error) {
			t.Helper()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.RegisterActivity(sta.getTopologyContext)
			val, err := env.ExecuteActivity(sta.getTopologyContext, args)
			if err != nil {
				return nil, err
			}
			var res getTopologyContextResult
			if err := val.Get(&res); err != nil {
				t.Fatalf("decode: %v", err)
			}
			return &res, nil
		}

		t.Run("rack blocks in one domain — one entry, multi_domain false", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "fabric001-R01-T01"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "fabric001-R02-T01"},
			})
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"fabric001-R01-T01": "fabric001",
				"fabric001-R02-T01": "fabric001",
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 1 {
				t.Fatalf("len: got %d, want 1", len(got.Domains))
			}
			if got.Domains[0].DomainID != "fabric001" {
				t.Errorf("DomainID: got %q, want fabric001", got.Domains[0].DomainID)
			}
			if len(got.Domains[0].FailedHostnames) != 2 {
				t.Errorf("FailedHostnames: got %d, want 2", len(got.Domains[0].FailedHostnames))
			}
			if got.Domains[0].TotalHostnames != 2 {
				t.Errorf("TotalHostnames: got %d, want 2", got.Domains[0].TotalHostnames)
			}
			if got.MultiDomain {
				t.Error("MultiDomain: got true, want false (single domain)")
			}
		})

		t.Run("multi domain — sorted DESC by failed count, multi_domain true", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-b-node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "rack-a-node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t3", errMsg: "e3", hostname: "rack-a-node-2"},
			})
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"rack-a-node-1": "rack-a",
				"rack-a-node-2": "rack-a",
				"rack-b-node-1": "rack-b",
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 2 {
				t.Fatalf("len: got %d, want 2", len(got.Domains))
			}
			// DESC by len(FailedHostnames): rack-a (2) first, rack-b (1) second.
			if got.Domains[0].DomainID != "rack-a" || len(got.Domains[0].FailedHostnames) != 2 {
				t.Errorf("Domains[0]: got %+v, want rack-a with 2 failed", got.Domains[0])
			}
			if got.Domains[1].DomainID != "rack-b" || len(got.Domains[1].FailedHostnames) != 1 {
				t.Errorf("Domains[1]: got %+v, want rack-b with 1 failed", got.Domains[1])
			}
			if !got.MultiDomain {
				t.Error("MultiDomain: got false, want true (2 domains)")
			}
		})

		t.Run("no failed hostnames returns empty domains", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			// Seed with hostname=="" — no failure carries a host, so no
			// failed hostnames exist; activity returns empty domains.
			seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1"},
			})
			// Look up the summary just seeded.
			var summaryID int64
			if err := pool.QueryRow(t.Context(), `SELECT MAX(id) FROM screentest_run_summaries`).Scan(&summaryID); err != nil {
				t.Fatalf("query summary: %v", err)
			}
			np := &mockTopologyProvider{}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 0 {
				t.Errorf("Domains: got %d, want 0 (no failed hosts)", len(got.Domains))
			}
			if got.MultiDomain {
				t.Error("MultiDomain: got true, want false")
			}
		})

		t.Run("rack naming pattern not configured returns empty domains", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-a-node-1"},
			})
			np := &mockTopologyProvider{domainNameNotConfigured: true}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 0 {
				t.Errorf("Domains: got %d, want 0 (rack naming pattern absent)", len(got.Domains))
			}
			if got.MultiDomain {
				t.Error("MultiDomain: got true, want false")
			}
		})

		t.Run("invalid summaryID returns InvalidArgument NonRetryable", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			_, err := run(t, build(&mockTopologyProvider{}), getTopologyContextArgs{SummaryID: 0})
			if err == nil {
				t.Fatal("expected error for summaryID=0")
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
			}
			if !appErr.NonRetryable() {
				t.Errorf("expected NonRetryable, got retryable: %v", appErr)
			}
			if appErr.Type() != "InvalidArgument" {
				t.Errorf("Type: got %q, want %q", appErr.Type(), "InvalidArgument")
			}
		})

		t.Run("per-hostname pattern miss is silently dropped", func(t *testing.T) {
			// rack-a-node-1 is mapped; rack-mystery-node-5 is not in the
			// domainNameByHost map so GetDomainName returns a per-hostname
			// error (NOT the not-configured config-level error). Activity
			// should drop the unmapped host silently and surface the
			// mapped one.
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-a-node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "rack-mystery-node-5"},
			})
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"rack-a-node-1": "rack-a",
				// rack-mystery-node-5 absent → per-host pattern-miss error
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 1 || got.Domains[0].DomainID != "rack-a" {
				t.Errorf("expected single rack-a entry, got %+v", got.Domains)
			}
			if len(got.Domains[0].FailedHostnames) != 1 || got.Domains[0].FailedHostnames[0] != "rack-a-node-1" {
				t.Errorf("FailedHostnames: got %v, want [rack-a-node-1] (unmapped host dropped)", got.Domains[0].FailedHostnames)
			}
		})

		t.Run("TotalHostnames counts run participants, FailedHostnames counts failures", func(t *testing.T) {
			// Two hosts participate in the run (rack-a-node-1 + rack-a-node-2);
			// only rack-a-node-1 has a failure. passedHostname registers
			// rack-a-node-2 in screentest_runs_nodes but NOT in
			// screentest_run_results_nodes (no failure under this summary).
			// Expect total=2, failed=1 — the "X of Y" PROMPT signal.
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-a-node-1", passedHostname: "rack-a-node-2"},
			})
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"rack-a-node-1": "rack-a",
				"rack-a-node-2": "rack-a",
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 1 {
				t.Fatalf("len(domains): got %d, want 1", len(got.Domains))
			}
			if got.Domains[0].TotalHostnames != 2 {
				t.Errorf("TotalHostnames: got %d, want 2 (rack-a has 2 nodes in run)", got.Domains[0].TotalHostnames)
			}
			if len(got.Domains[0].FailedHostnames) != 1 || got.Domains[0].FailedHostnames[0] != "rack-a-node-1" {
				t.Errorf("FailedHostnames: got %v, want [rack-a-node-1]", got.Domains[0].FailedHostnames)
			}
		})

		t.Run("orphan failed host (in run_results_nodes but not runs_nodes) normalizes TotalHostnames", func(t *testing.T) {
			// Data-inconsistency edge case: a failure is recorded against a
			// hostname in screentest_run_results_nodes, but the hostname is
			// absent from screentest_runs_nodes (run participants). Without
			// normalization, TotalHostnames would be 0 while FailedHostnames
			// is non-empty — "X of 0 failed". The fix forces total >= failed
			// per domain.
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-a-node-1"},
			})
			// Manually insert a failure-only host (no screentest_runs_nodes row).
			// We need an additional failure row pointing at the same result with
			// a different hostname — use the same result_id from the prior seed
			// and add a result_id-only host link.
			var resultID int64
			if err := pool.QueryRow(t.Context(),
				`SELECT result_id FROM screentest_run_results_nodes WHERE hostname = @hostname LIMIT 1`,
				pgx.NamedArgs{"hostname": "rack-a-node-1"}).Scan(&resultID); err != nil {
				t.Fatalf("lookup result_id: %v", err)
			}
			if _, err := pool.Exec(t.Context(),
				`INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
				 VALUES (@tenant_uuid, @result_id, @hostname, @status)`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": resultID, "hostname": "rack-b-orphan-1", "status": results.StatusFailed}); err != nil {
				t.Fatalf("insert orphan node row: %v", err)
			}
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"rack-a-node-1":   "rack-a",
				"rack-b-orphan-1": "rack-b",
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			// Both domains should appear; rack-b has 1 failed host and was NOT in
			// allHosts (no runs_nodes entry), so without normalization total=0.
			var bEntry *domainTopologyItem
			for i := range got.Domains {
				if got.Domains[i].DomainID == "rack-b" {
					bEntry = &got.Domains[i]
				}
			}
			if bEntry == nil {
				t.Fatalf("rack-b missing from result; got %+v", got.Domains)
			}
			if bEntry.TotalHostnames < len(bEntry.FailedHostnames) {
				t.Errorf("rack-b TotalHostnames < FailedHostnames: total=%d, failed=%d (invariant violated)",
					bEntry.TotalHostnames, len(bEntry.FailedHostnames))
			}
			if bEntry.TotalHostnames != 1 || len(bEntry.FailedHostnames) != 1 {
				t.Errorf("rack-b expected (total=1, failed=1) after normalization, got total=%d failed=%v",
					bEntry.TotalHostnames, bEntry.FailedHostnames)
			}
		})

		t.Run("tied failed-count breaks tie ASC by DomainID", func(t *testing.T) {
			// rack-a and rack-b each have 2 failures; rack-c has 1. Expect
			// order: rack-a (tie ASC), rack-b (tie ASC), rack-c.
			truncateClassificationTables(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "rack-b-node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t2", errMsg: "e2", hostname: "rack-b-node-2"},
				{state: results.ClassificationStateAgentClassified, testName: "t3", errMsg: "e3", hostname: "rack-a-node-1"},
				{state: results.ClassificationStateAgentClassified, testName: "t4", errMsg: "e4", hostname: "rack-a-node-2"},
				{state: results.ClassificationStateAgentClassified, testName: "t5", errMsg: "e5", hostname: "rack-c-node-1"},
			})
			np := &mockTopologyProvider{domainNameByHost: map[string]string{
				"rack-a-node-1": "rack-a", "rack-a-node-2": "rack-a",
				"rack-b-node-1": "rack-b", "rack-b-node-2": "rack-b",
				"rack-c-node-1": "rack-c",
			}}
			got, err := run(t, build(np), getTopologyContextArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Domains) != 3 {
				t.Fatalf("len(domains): got %d, want 3", len(got.Domains))
			}
			if got.Domains[0].DomainID != "rack-a" {
				t.Errorf("Domains[0]: got %q, want rack-a (ASC tiebreak)", got.Domains[0].DomainID)
			}
			if got.Domains[1].DomainID != "rack-b" {
				t.Errorf("Domains[1]: got %q, want rack-b", got.Domains[1].DomainID)
			}
			if got.Domains[2].DomainID != "rack-c" {
				t.Errorf("Domains[2]: got %q, want rack-c (lowest count)", got.Domains[2].DomainID)
			}
		})
	})

	// getNodeFailureHistoryBySummary: store-level tests cover SQL contract;
	// this group pins the activity wrapper through the Temporal
	// serialization boundary.
	t.Run("getNodeFailureHistoryBySummary", func(t *testing.T) {
		build := func() *screentestActivities {
			return &screentestActivities{module: &Module{
				pool:             pool,
				logger:           logger,
				config:           &ModuleConfig{},
				runAnalysisStore: store,
			}}
		}
		run := func(t *testing.T, sta *screentestActivities, args getNodeFailureHistoryBySummaryArgs) (*getNodeFailureHistoryBySummaryResult, error) {
			t.Helper()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestActivityEnvironment()
			env.RegisterActivity(sta.getNodeFailureHistoryBySummary)
			val, err := env.ExecuteActivity(sta.getNodeFailureHistoryBySummary, args)
			if err != nil {
				return nil, err
			}
			var res getNodeFailureHistoryBySummaryResult
			if err := val.Get(&res); err != nil {
				t.Fatalf("decode: %v", err)
			}
			return &res, nil
		}

		t.Run("returns per-host bundle end-to-end", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			truncateNodeHistory(t, t.Context(), pool)
			summaryID, _ := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
				{state: results.ClassificationStateAgentClassified, testName: "t1", errMsg: "e1", hostname: "node-a"},
			})
			got, err := run(t, build(), getNodeFailureHistoryBySummaryArgs{SummaryID: summaryID})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Nodes) != 1 || got.Nodes[0].Hostname != "node-a" {
				t.Errorf("expected single node-a bundle, got %+v", got)
			}
		})

		t.Run("invalid summaryID returns InvalidArgument NonRetryable", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			_, err := run(t, build(), getNodeFailureHistoryBySummaryArgs{SummaryID: 0})
			if err == nil {
				t.Fatal("expected error for summaryID=0")
			}
			var appErr *temporal.ApplicationError
			if !errors.As(err, &appErr) {
				t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
			}
			if !appErr.NonRetryable() {
				t.Errorf("expected NonRetryable, got retryable")
			}
			if appErr.Type() != "InvalidArgument" {
				t.Errorf("Type: got %q, want InvalidArgument", appErr.Type())
			}
		})

		t.Run("missing summary returns empty list", func(t *testing.T) {
			truncateClassificationTables(t, t.Context(), pool)
			got, err := run(t, build(), getNodeFailureHistoryBySummaryArgs{SummaryID: 99999})
			if err != nil {
				t.Fatalf("activity: %v", err)
			}
			if len(got.Nodes) != 0 {
				t.Errorf("expected empty nodes, got %d", len(got.Nodes))
			}
		})
	})
}
