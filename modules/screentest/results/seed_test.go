// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestSyntheticFailureDataCompleteness(t *testing.T) {
	allTestNames := append([]string{}, mnstTestNames...)
	for _, spec := range snstSeedTests {
		allTestNames = append(allTestNames, spec.registryKey)
	}
	seen := make(map[string]bool)
	for _, name := range allTestNames {
		if seen[name] {
			continue
		}
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			data, ok := syntheticFailureDataRegistry[name]
			if !ok {
				t.Errorf("missing registry entry for test type: %s", name)
				return
			}
			if len(data.failureReasons) == 0 {
				t.Errorf("test %s has no failure reasons", name)
			}
			if data.normalizedReason == "" {
				t.Errorf("test %s has empty normalized reason", name)
			}
			if data.category == "" {
				t.Errorf("test %s has empty category", name)
			}
			if data.severity == "" {
				t.Errorf("test %s has empty severity", name)
			}
			if data.rootCause == "" {
				t.Errorf("test %s has empty root cause", name)
			}
		})
	}
}

func TestSyntheticFailureDataHelpers(t *testing.T) {
	tests := []struct {
		name             string
		testName         string
		expectSteps      bool
		expectCategory   string
		expectSeverity   string
		expectNormalized string
	}{
		{
			name:             "healthcheck",
			testName:         "healthcheck",
			expectSteps:      false,
			expectCategory:   "GPU",
			expectSeverity:   "critical",
			expectNormalized: "GPU health check failure",
		},
		{
			name:             "single_node_nccl_has_steps",
			testName:         "single_node_nccl",
			expectSteps:      true,
			expectCategory:   "NETWORK",
			expectSeverity:   "high",
			expectNormalized: "Intra-node NCCL failure",
		},
		{
			name:             "multinccl_has_steps",
			testName:         "multinccl",
			expectSteps:      true,
			expectCategory:   "NETWORK",
			expectSeverity:   "critical",
			expectNormalized: "Multi-node NCCL collective failure",
		},
		{
			name:             "multiperf",
			testName:         "multiperf",
			expectSteps:      false,
			expectCategory:   "NETWORK",
			expectSeverity:   "high",
			expectNormalized: "Multi-node performance degradation",
		},
		{
			name:             "unknown_test",
			testName:         "totally_unknown_name",
			expectSteps:      false,
			expectCategory:   "UNKNOWN",
			expectSeverity:   "medium",
			expectNormalized: "Test execution failure",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := getFailureReason(tt.testName, 0)
			if reason == "" {
				t.Error("getFailureReason returned empty string")
			}

			step := getTestStep(tt.testName, 0)
			if tt.expectSteps && step == nil {
				t.Error("expected test steps but got nil")
			}
			if !tt.expectSteps && step != nil {
				t.Error("expected no test steps but got non-nil")
			}

			normalized := getNormalizedReason(tt.testName)
			if normalized != tt.expectNormalized {
				t.Errorf("getNormalizedReason() = %q, want %q", normalized, tt.expectNormalized)
			}

			category, severity := categorizeFailure(tt.testName)
			if category != tt.expectCategory {
				t.Errorf("categorizeFailure() category = %q, want %q", category, tt.expectCategory)
			}
			if severity != tt.expectSeverity {
				t.Errorf("categorizeFailure() severity = %q, want %q", severity, tt.expectSeverity)
			}

			rootCause := getLikelyRootCause(tt.testName)
			if rootCause == "" {
				t.Error("getLikelyRootCause returned empty string")
			}
		})
	}
}

func TestGroupHostnamesByRack(t *testing.T) {
	nonRackHostnames := make([]string, maxSeedRacks*maxSeedNodesPerRack)
	for i := range nonRackHostnames {
		nonRackHostnames[i] = fmt.Sprintf("gpu-%05d", i+1)
	}

	nvlHostnames := make([]string, 0, maxSeedRacks*maxSeedNodesPerRack)
	wantNVLRacks := make([][]string, maxSeedRacks)
	for rack := 1; rack <= maxSeedRacks; rack++ {
		for node := 1; node <= maxSeedNodesPerRack; node++ {
			hostname := fmt.Sprintf("gpu-rack-a%03d-T%02d", rack, node)
			nvlHostnames = append(nvlHostnames, hostname)
			wantNVLRacks[rack-1] = append(wantNVLRacks[rack-1], hostname)
		}
	}

	tests := []struct {
		name      string
		hostnames []string
		want      [][]string
	}{
		{
			name:      "non-rack hostnames keep a single-rack report",
			hostnames: nonRackHostnames,
			want:      [][]string{nonRackHostnames[:maxSeedNodesPerRack]},
		},
		{
			name:      "three NVL racks remain available for domain scenarios",
			hostnames: nvlHostnames,
			want:      wantNVLRacks,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := groupHostnamesByRack(tt.hostnames)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("groupHostnamesByRack() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPrepopulateDB(t *testing.T) {
	const clusterID = "test-cluster"

	t.Run("CreatesExpectedRecords", func(t *testing.T) {
		ctx := t.Context()
		pool := dbtest.NewMaestroTestDB(t)

		// Three nodes in each of the three scenario racks: gpu-rack-a001 fails at
		// MNST (two orchestrations), gpu-rack-a002 is fully green through WLST,
		// gpu-rack-a003 is mid-run with MRST still executing. Rack 1 needs a third
		// node so its pipeline seeding exercises the main PHASE_FAILED group
		// alongside the missing (T01) and breakfix (T02) special cases.
		nodes := []string{
			"gpu-rack-a001-T01", "gpu-rack-a001-T02", "gpu-rack-a001-T03",
			"gpu-rack-a002-T01", "gpu-rack-a002-T02", "gpu-rack-a002-T03",
			"gpu-rack-a003-T01", "gpu-rack-a003-T02", "gpu-rack-a003-T03",
		}
		for _, nodeID := range nodes {
			_, err := pool.Exec(ctx,
				`INSERT INTO slurm_nodes (cluster_id, node_id, scontrol_state) VALUES ($1, $2, $3)`,
				clusterID, nodeID, []string{"IDLE"},
			)
			if err != nil {
				t.Fatalf("failed to insert slurm node %s: %v", nodeID, err)
			}
			_, err = pool.Exec(ctx,
				`INSERT INTO datacenter_nodes (datacenter_node_id, cluster_id, hostname, sync_status)
				 VALUES ($1, $2, $3, 'current')`,
				"dcn-"+nodeID, clusterID, nodeID,
			)
			if err != nil {
				t.Fatalf("failed to insert registry row for %s: %v", nodeID, err)
			}
		}

		count, err := PrepopulateDB(ctx, pool, clusterID)
		if err != nil {
			t.Fatalf("PrepopulateDB() failed: %v", err)
		}

		const nodesPerRack = 3
		const numOrchestrations = 4
		// Each orchestration: 1 parent + nodesPerRack SNST children + 1 MNST
		// child, plus one child per MRST/WLST phase where the scenario runs it.
		expectedRuns := 2*(1+nodesPerRack+1) + // gpu-rack-a001: two SNST+MNST orchestrations
			(1 + nodesPerRack + 1 + 2) + // gpu-rack-a002: green through MRST and WLST
			(1 + nodesPerRack + 1 + 1) // gpu-rack-a003: MRST still running
		if count != expectedRuns {
			t.Errorf("PrepopulateDB() returned %d runs, want %d", count, expectedRuns)
		}

		var runCount int
		err = pool.QueryRow(ctx, `SELECT COUNT(*) FROM screentest_runs`).Scan(&runCount)
		if err != nil {
			t.Fatalf("failed to count screentest_runs: %v", err)
		}
		if runCount != numOrchestrations {
			t.Errorf("expected %d screentest_runs (one per orchestration), got %d", numOrchestrations, runCount)
		}

		// Per completed orchestration: one summary per SNST child plus one per
		// multi-node phase child; the still-running MRST has no summary yet.
		expectedSummaries := 2*(nodesPerRack+1) + (nodesPerRack + 1 + 2) + (nodesPerRack + 1)
		var summaryCount int
		err = pool.QueryRow(ctx, `SELECT COUNT(*) FROM screentest_run_summaries`).Scan(&summaryCount)
		if err != nil {
			t.Fatalf("failed to count screentest_run_summaries: %v", err)
		}
		if summaryCount != expectedSummaries {
			t.Errorf("expected %d summaries, got %d", expectedSummaries, summaryCount)
		}

		// Structural invariant: every summary's total_tests must equal its actual result count
		var mismatchCount int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_run_summaries s
			WHERE s.total_tests != (SELECT COUNT(*) FROM screentest_run_results r WHERE r.summary_id = s.id)
		`).Scan(&mismatchCount)
		if err != nil {
			t.Fatalf("failed to check summary-results invariant: %v", err)
		}
		if mismatchCount != 0 {
			t.Errorf("found %d summaries where total_tests != actual result count", mismatchCount)
		}

		// Completed workflows must preserve the production ordering from test
		// results through the parent, without projecting completed data forward.
		var groupsBeforeResults, phasesBeforeGroups, parentsBeforePhases int
		var futureHistoryEvents, futureResults int
		err = pool.QueryRow(ctx, `
			WITH result_ends AS (
				SELECT s.tenant_uuid, s.run_id, MAX(r.end_time) AS result_end
				FROM screentest_run_summaries s
				JOIN screentest_run_results r ON r.summary_id = s.id
				GROUP BY s.tenant_uuid, s.run_id
			), group_terminals AS (
				SELECT tenant_uuid, orchestration_id, phase_number, run_id,
					MIN(occurred_at) AS group_terminal,
					MAX(occurred_at) AS latest_group_terminal
				FROM screentest_history
				WHERE entity_type = 'group' AND event_type IN ('PASSED', 'FAILED')
				GROUP BY tenant_uuid, orchestration_id, phase_number, run_id
			), latest_group_terminals AS (
				SELECT tenant_uuid, orchestration_id, phase_number,
					MAX(latest_group_terminal) AS group_terminal
				FROM group_terminals
				GROUP BY tenant_uuid, orchestration_id, phase_number
			), phase_terminals AS (
				SELECT tenant_uuid, orchestration_id, phase_number,
					MIN(occurred_at) AS phase_terminal
				FROM screentest_history
				WHERE entity_type = 'phase' AND event_type IN ('PASSED', 'FAILED')
				GROUP BY tenant_uuid, orchestration_id, phase_number
			), latest_phase_terminals AS (
				SELECT tenant_uuid, orchestration_id, MAX(phase_terminal) AS phase_terminal
				FROM phase_terminals
				GROUP BY tenant_uuid, orchestration_id
			), completed_orchestrations AS (
				SELECT DISTINCT h.tenant_uuid, h.orchestration_id
				FROM screentest_history h
				JOIN screentest_runs r
					ON r.tenant_uuid = h.tenant_uuid AND r.run_id = h.run_id
				WHERE h.entity_type = 'orchestration' AND r.status = 'COMPLETED'
			), orchestration_terminals AS (
				SELECT tenant_uuid, orchestration_id, MIN(occurred_at) AS orchestration_terminal
				FROM screentest_history
				WHERE entity_type = 'orchestration' AND event_type IN ('PASSED', 'FAILED')
				GROUP BY tenant_uuid, orchestration_id
			)
			SELECT
				(SELECT COUNT(*)
				 FROM result_ends r
				 LEFT JOIN group_terminals g
					ON g.tenant_uuid = r.tenant_uuid AND g.run_id = r.run_id
				 WHERE r.result_end IS NULL OR g.group_terminal IS NULL
					OR g.group_terminal <= r.result_end),
				(SELECT COUNT(*)
				 FROM latest_group_terminals g
				 LEFT JOIN phase_terminals p
					ON p.tenant_uuid = g.tenant_uuid
					AND p.orchestration_id = g.orchestration_id
					AND p.phase_number = g.phase_number
				 WHERE p.phase_terminal IS NULL OR p.phase_terminal <= g.group_terminal),
				(SELECT COUNT(*)
				 FROM completed_orchestrations c
				 LEFT JOIN latest_phase_terminals p
					ON p.tenant_uuid = c.tenant_uuid AND p.orchestration_id = c.orchestration_id
				 LEFT JOIN orchestration_terminals o
					ON o.tenant_uuid = c.tenant_uuid AND o.orchestration_id = c.orchestration_id
				 WHERE p.phase_terminal IS NULL OR o.orchestration_terminal IS NULL
					OR o.orchestration_terminal <= p.phase_terminal),
				(SELECT COUNT(*) FROM screentest_history WHERE occurred_at > NOW()),
				(SELECT COUNT(*) FROM screentest_run_results WHERE end_time > NOW())
		`).Scan(&groupsBeforeResults, &phasesBeforeGroups, &parentsBeforePhases, &futureHistoryEvents, &futureResults)
		if err != nil {
			t.Fatalf("failed to check seeded workflow chronology: %v", err)
		}
		if groupsBeforeResults != 0 {
			t.Errorf("found %d completed groups that did not finish after their test results", groupsBeforeResults)
		}
		if phasesBeforeGroups != 0 {
			t.Errorf("found %d completed phases that did not finish after their groups", phasesBeforeGroups)
		}
		if parentsBeforePhases != 0 {
			t.Errorf("found %d completed orchestrations that did not finish after their phases", parentsBeforePhases)
		}
		if futureHistoryEvents != 0 || futureResults != 0 {
			t.Errorf("found %d future history events and %d future test results", futureHistoryEvents, futureResults)
		}

		// Hostname-bearing history events must resolve their registry
		// datacenter_node_id; hostname-less (orchestration/phase) events stay NULL.
		var hostnameEvents, resolvedEvents, hostnameLessResolved int
		err = pool.QueryRow(ctx, `
			SELECT
				COUNT(*) FILTER (WHERE hostname IS NOT NULL),
				COUNT(*) FILTER (WHERE hostname IS NOT NULL AND datacenter_node_id = 'dcn-' || hostname),
				COUNT(*) FILTER (WHERE hostname IS NULL AND datacenter_node_id IS NOT NULL)
			FROM screentest_history
		`).Scan(&hostnameEvents, &resolvedEvents, &hostnameLessResolved)
		if err != nil {
			t.Fatalf("failed to check history datacenter_node_id resolution: %v", err)
		}
		if hostnameEvents == 0 {
			t.Error("expected seeded history events with hostnames")
		}
		if resolvedEvents != hostnameEvents {
			t.Errorf("expected all %d hostname-bearing history events to resolve datacenter_node_id, got %d", hostnameEvents, resolvedEvents)
		}
		if hostnameLessResolved != 0 {
			t.Errorf("expected hostname-less history events to keep NULL datacenter_node_id, got %d resolved", hostnameLessResolved)
		}

		orchRows, err := pool.Query(ctx, `
			SELECT DISTINCT run_id FROM screentest_history WHERE entity_type = 'orchestration'
		`)
		if err != nil {
			t.Fatalf("failed to query orchestration run_ids: %v", err)
		}
		orchRunIDs, collectErr := pgx.CollectRows(orchRows, pgx.RowTo[string])
		if collectErr != nil {
			t.Fatalf("failed to collect orchestration run_ids: %v", collectErr)
		}

		groupRows, err := pool.Query(ctx, `
			SELECT DISTINCT run_id FROM screentest_history WHERE entity_type = 'group'
		`)
		if err != nil {
			t.Fatalf("failed to query group run_ids: %v", err)
		}
		groupRunIDs, collectErr := pgx.CollectRows(groupRows, pgx.RowTo[string])
		if collectErr != nil {
			t.Fatalf("failed to collect group run_ids: %v", collectErr)
		}

		orchSet := make(map[string]bool)
		for _, id := range orchRunIDs {
			orchSet[id] = true
		}

		childRunIDCount := 0
		for _, gid := range groupRunIDs {
			if !orchSet[gid] {
				childRunIDCount++
			}
		}
		if childRunIDCount == 0 {
			t.Error("expected group history events to use DIFFERENT run_ids from orchestration (child workflow IDs)")
		}

		summaryRows, err := pool.Query(ctx, `SELECT DISTINCT run_id FROM screentest_run_summaries`)
		if err != nil {
			t.Fatalf("failed to query summary run_ids: %v", err)
		}
		summaryRunIDs, collectErr := pgx.CollectRows(summaryRows, pgx.RowTo[string])
		if collectErr != nil {
			t.Fatalf("failed to collect summary run_ids: %v", collectErr)
		}

		summaryMatchesChild := 0
		groupSet := make(map[string]bool)
		for _, gid := range groupRunIDs {
			groupSet[gid] = true
		}
		for _, sid := range summaryRunIDs {
			if groupSet[sid] {
				summaryMatchesChild++
			}
		}
		if summaryMatchesChild == 0 {
			t.Error("expected summary run_ids to match group (child) run_ids")
		}

		var phaseRowsUsingParentRun int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_history h_phase
			JOIN screentest_history h_parent
				ON h_phase.orchestration_id = h_parent.orchestration_id
			WHERE h_phase.entity_type = 'phase'
				AND h_parent.entity_type = 'orchestration'
				AND h_phase.run_id = h_parent.run_id
		`).Scan(&phaseRowsUsingParentRun)
		if err != nil {
			t.Fatalf("failed to count phase rows using parent run_id: %v", err)
		}
		if phaseRowsUsingParentRun != 0 {
			t.Errorf("expected phase rows to use child run_ids, got %d rows using parent run_id", phaseRowsUsingParentRun)
		}

		var phaseRowsUsingParentWorkflow int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_history h_phase
			JOIN screentest_history h_parent
				ON h_phase.orchestration_id = h_parent.orchestration_id
			WHERE h_phase.entity_type = 'phase'
				AND h_parent.entity_type = 'orchestration'
				AND h_phase.workflow_id = h_parent.workflow_id
		`).Scan(&phaseRowsUsingParentWorkflow)
		if err != nil {
			t.Fatalf("failed to count phase rows using parent workflow_id: %v", err)
		}
		if phaseRowsUsingParentWorkflow != 0 {
			t.Errorf("expected phase rows to use child workflow_ids, got %d rows using parent workflow_id", phaseRowsUsingParentWorkflow)
		}

		var phaseRunCount int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT run_id) FROM screentest_history
			WHERE entity_type = 'phase'
		`).Scan(&phaseRunCount)
		if err != nil {
			t.Fatalf("failed to count phase run_ids: %v", err)
		}
		// gpu-rack-a001: 2 × (SNST, MNST, Housekeeping, Collection); gpu-rack-a002 adds
		// MRST and WLST; in-progress gpu-rack-a003 has no bookkeeping phases yet.
		expectedPhaseRunCount := 2*4 + 6 + 3
		if phaseRunCount != expectedPhaseRunCount {
			t.Errorf("expected %d phase run_ids, got %d", expectedPhaseRunCount, phaseRunCount)
		}

		var phaseWorkflowNameMismatches int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_history
			WHERE entity_type = 'phase'
				AND workflow_id NOT LIKE $1
		`, seedWorkflowIDPrefix+"phase-%").Scan(&phaseWorkflowNameMismatches)
		if err != nil {
			t.Fatalf("failed to count phase workflow name mismatches: %v", err)
		}
		if phaseWorkflowNameMismatches != 0 {
			t.Errorf("expected all phase workflow IDs to use the seeded phase shape, got %d mismatches", phaseWorkflowNameMismatches)
		}

		// Verify result_path format matches production (s3://maestro/...)
		var sampleResultPath string
		err = pool.QueryRow(ctx, `SELECT result_path FROM screentest_run_summaries WHERE result_path != '' LIMIT 1`).Scan(&sampleResultPath)
		if err != nil {
			t.Fatalf("failed to query result_path: %v", err)
		}
		if len(sampleResultPath) < 12 || sampleResultPath[:12] != "s3://maestro" {
			t.Errorf("result_path should start with 's3://maestro', got %q", sampleResultPath)
		}

		// Verify artifact_path format (no per-run UUID, matches production)
		var sampleArtifactPath string
		err = pool.QueryRow(ctx, `SELECT artifact_path FROM screentest_run_results WHERE artifact_path != '' LIMIT 1`).Scan(&sampleArtifactPath)
		if err != nil {
			t.Fatalf("failed to query artifact_path: %v", err)
		}
		if len(sampleArtifactPath) < 10 || sampleArtifactPath[:10] != "artifacts/" {
			t.Errorf("artifact_path should start with 'artifacts/', got %q", sampleArtifactPath)
		}

		// Verify MNST test names match production
		var mnstTestName string
		err = pool.QueryRow(ctx, `
			SELECT DISTINCT r.test_name FROM screentest_run_results r
			JOIN screentest_run_summaries s ON r.summary_id = s.id
			WHERE s.test_type = 'MNST' LIMIT 1
		`).Scan(&mnstTestName)
		if err != nil {
			t.Fatalf("failed to query MNST test name: %v", err)
		}
		if mnstTestName != "multinccl" && mnstTestName != "multiperf" {
			t.Errorf("MNST test name should be 'multinccl' or 'multiperf', got %q", mnstTestName)
		}

		var mnstGroupEventsWithoutHostname int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_history
			WHERE entity_type = 'group'
				AND phase_number = 2
				AND hostname IS NULL
		`).Scan(&mnstGroupEventsWithoutHostname)
		if err != nil {
			t.Fatalf("failed to count MNST group events without hostname: %v", err)
		}
		if mnstGroupEventsWithoutHostname != 0 {
			t.Errorf("expected no MNST group history events without hostname, got %d", mnstGroupEventsWithoutHostname)
		}

		var mnstGroupHostEvents int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_history
			WHERE entity_type = 'group'
				AND phase_number = 2
				AND hostname IS NOT NULL
		`).Scan(&mnstGroupHostEvents)
		if err != nil {
			t.Fatalf("failed to count MNST group events with hostname: %v", err)
		}
		expectedMNSTGroupHostEvents := numOrchestrations * nodesPerRack * 2
		if mnstGroupHostEvents != expectedMNSTGroupHostEvents {
			t.Errorf("expected %d MNST per-host group history events, got %d", expectedMNSTGroupHostEvents, mnstGroupHostEvents)
		}

		var mnstChildRuns int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT run_id) FROM screentest_history
			WHERE entity_type = 'group'
				AND phase_number = 2
		`).Scan(&mnstChildRuns)
		if err != nil {
			t.Fatalf("failed to count MNST child runs: %v", err)
		}
		if mnstChildRuns != numOrchestrations {
			t.Errorf("expected %d MNST child runs, got %d", numOrchestrations, mnstChildRuns)
		}

		// Tags should exist
		rows, qryErr := pool.Query(ctx, "SELECT count(*) from screentest_run_tag group by run_id")
		if qryErr != nil {
			t.Fatalf("Failed to query tags: %s", qryErr.Error())
		}
		tagCounts, collectErr := pgx.CollectRows(rows, pgx.RowTo[int])
		if collectErr != nil {
			t.Fatalf("failed to collect tag counts: %s", collectErr.Error())
		}
		for _, c := range tagCounts {
			if c < 1 {
				t.Errorf("all runs should have at least one tag, got %d", c)
			}
		}

		// Green rack: MRST and WLST completed for every node.
		for _, kind := range []string{"MRST", "WLST"} {
			var passed int
			err = pool.QueryRow(ctx, `
				SELECT COUNT(*) FROM screentest_history
				WHERE entity_type = 'group' AND test_kind = $1
					AND event_type = 'PASSED' AND hostname LIKE 'gpu-rack-a002-%'
			`, kind).Scan(&passed)
			if err != nil {
				t.Fatalf("failed to count green %s group events: %v", kind, err)
			}
			if passed != nodesPerRack {
				t.Errorf("expected %d PASSED %s group events for the green rack, got %d", nodesPerRack, kind, passed)
			}
		}

		// In-progress rack: MRST stays RUNNING at every level with an active
		// temporal_runs row, and WLST has not started.
		var mrstRunning, mrstTerminal, wlstEvents, phaseRunning, phaseTerminal, parentTerminal int
		err = pool.QueryRow(ctx, `
			WITH in_progress_orchestration AS (
				SELECT DISTINCT orchestration_id
				FROM screentest_history
				WHERE entity_type = 'group' AND hostname LIKE 'gpu-rack-a003-%'
			)
			SELECT
				COUNT(*) FILTER (WHERE entity_type = 'group' AND test_kind = 'MRST' AND event_type = 'RUNNING'),
				COUNT(*) FILTER (WHERE entity_type = 'group' AND test_kind = 'MRST' AND event_type != 'RUNNING'),
				COUNT(*) FILTER (WHERE test_kind = 'WLST'),
				COUNT(*) FILTER (WHERE entity_type = 'phase' AND test_kind = 'MRST' AND event_type = 'RUNNING'),
				COUNT(*) FILTER (WHERE entity_type = 'phase' AND test_kind = 'MRST' AND event_type != 'RUNNING'),
				COUNT(*) FILTER (WHERE entity_type = 'orchestration' AND event_type != 'RUNNING')
			FROM screentest_history
			WHERE orchestration_id IN (SELECT orchestration_id FROM in_progress_orchestration)
		`).Scan(&mrstRunning, &mrstTerminal, &wlstEvents, &phaseRunning, &phaseTerminal, &parentTerminal)
		if err != nil {
			t.Fatalf("failed to count in-progress rack events: %v", err)
		}
		if mrstRunning != nodesPerRack || mrstTerminal != 0 || wlstEvents != 0 {
			t.Errorf("in-progress rack: got %d RUNNING / %d terminal MRST events and %d WLST events, want %d/0/0",
				mrstRunning, mrstTerminal, wlstEvents, nodesPerRack)
		}
		if phaseRunning != 1 || phaseTerminal != 0 || parentTerminal != 0 {
			t.Errorf("in-progress rack: got %d RUNNING / %d terminal MRST phase events and %d parent terminal events, want 1/0/0",
				phaseRunning, phaseTerminal, parentTerminal)
		}

		var activeMRSTWorkflows int
		err = pool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT (h.workflow_id, h.run_id))
			FROM screentest_history h
			JOIN temporal_runs tr
				ON tr.workflow_id = h.workflow_id AND tr.run_id = h.run_id AND tr.status = 'RUNNING'
			WHERE h.entity_type = 'group' AND h.test_kind = 'MRST' AND h.hostname LIKE 'gpu-rack-a003-%'
		`).Scan(&activeMRSTWorkflows)
		if err != nil {
			t.Fatalf("failed to count active MRST temporal runs: %v", err)
		}
		if activeMRSTWorkflows != 1 {
			t.Errorf("expected the running MRST child workflow to have an active temporal_runs row, got %d", activeMRSTWorkflows)
		}

		var runningRuns int
		err = pool.QueryRow(ctx, `SELECT COUNT(*) FROM screentest_runs WHERE status = 'RUNNING'`).Scan(&runningRuns)
		if err != nil {
			t.Fatalf("failed to count RUNNING screentest_runs: %v", err)
		}
		if runningRuns != 1 {
			t.Errorf("expected exactly the in-progress orchestration to stay RUNNING, got %d", runningRuns)
		}

		// Exactly the in-progress parent orchestration and its running MRST
		// child get temporal_runs rows; without the parent's row its RUNNING
		// history event degrades to UNKNOWN.
		var temporalRuns int
		err = pool.QueryRow(ctx, `SELECT COUNT(*) FROM temporal_runs WHERE status = 'RUNNING'`).Scan(&temporalRuns)
		if err != nil {
			t.Fatalf("failed to count temporal_runs: %v", err)
		}
		if temporalRuns != 2 {
			t.Errorf("expected 2 seeded temporal_runs rows (parent orchestration + MRST child), got %d", temporalRuns)
		}

		// Touchless pipeline state: rack gpu-rack-a001 failed at MNST with one node
		// never seen by the pipeline (T01) and one routed to breakfix (T02);
		// rack gpu-rack-a002 graduated healthy; rack gpu-rack-a003 is still testing. The
		// projection must point at the transition that produced it.
		stateByHostname := make(map[string]string)
		stateRows, err := pool.Query(ctx, `
			SELECT ns.hostname, t.transition_type
			FROM screentest_pipeline_node_state ns
			JOIN screentest_pipeline_node_transitions t
				ON t.id = ns.last_transition_id AND t.tenant_uuid = ns.tenant_uuid
		`)
		if err != nil {
			t.Fatalf("failed to query pipeline node state: %v", err)
		}
		for stateRows.Next() {
			var hostname, transitionType string
			if err := stateRows.Scan(&hostname, &transitionType); err != nil {
				t.Fatalf("failed to scan pipeline node state row: %v", err)
			}
			stateByHostname[hostname] = transitionType
		}
		if err := stateRows.Err(); err != nil {
			t.Fatalf("pipeline node state rows: %v", err)
		}
		wantState := map[string]string{
			"gpu-rack-a001-T02": "ROUTED_TO_BREAKFIX", "gpu-rack-a001-T03": "PHASE_FAILED",
			"gpu-rack-a002-T01": "MOVED_TO_HEALTHY", "gpu-rack-a002-T02": "MOVED_TO_HEALTHY", "gpu-rack-a002-T03": "MOVED_TO_HEALTHY",
			"gpu-rack-a003-T01": "PHASE_STARTED", "gpu-rack-a003-T02": "PHASE_STARTED", "gpu-rack-a003-T03": "PHASE_STARTED",
		}
		if !reflect.DeepEqual(stateByHostname, wantState) {
			t.Errorf("pipeline node state = %v, want %v", stateByHostname, wantState)
		}

		// In-progress projections must attribute the running orchestration
		// (the touchless UI joins screentest_runs on it for runtimes).
		var attributedInProgress int
		if err := pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM screentest_pipeline_node_state ns
			JOIN screentest_runs sr ON sr.run_id = ns.current_screentest_orchestration_id
			WHERE ns.current_phase_status = 'IN_PROGRESS' AND sr.status = 'RUNNING'
		`).Scan(&attributedInProgress); err != nil {
			t.Fatalf("failed to check pipeline state attribution: %v", err)
		}
		if attributedInProgress != nodesPerRack {
			t.Errorf("expected %d IN_PROGRESS projections attributed to the RUNNING orchestration, got %d", nodesPerRack, attributedInProgress)
		}
	})

	t.Run("FallbackHostnamesWhenNoSlurmNodes", func(t *testing.T) {
		ctx := t.Context()
		pool := dbtest.NewMaestroTestDB(t)

		count, err := PrepopulateDB(ctx, pool, "empty-cluster")
		if err != nil {
			t.Fatalf("PrepopulateDB() should succeed with fallback hostnames, got error: %v", err)
		}
		if count == 0 {
			t.Error("PrepopulateDB() returned 0 runs with fallback hostnames")
		}

		var nodeCount int
		if err := pool.QueryRow(ctx, `SELECT COUNT(DISTINCT hostname) FROM screentest_run_results_nodes`).Scan(&nodeCount); err != nil {
			t.Fatalf("failed to count unique hostnames: %v", err)
		}
		if nodeCount != len(fallbackHostnames) {
			t.Errorf("expected %d unique hostnames (fallback), got %d", len(fallbackHostnames), nodeCount)
		}

		// The fallback hostnames span three racks, so every domain scenario
		// seeds even on a fresh database.
		var orchCount int
		if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM screentest_runs`).Scan(&orchCount); err != nil {
			t.Fatalf("failed to count screentest_runs: %v", err)
		}
		if orchCount != 4 {
			t.Errorf("expected all 4 orchestrations from fallback hostnames, got %d", orchCount)
		}

		// With no registry rows, history events keep NULL datacenter_node_id
		// and no pipeline node state is written.
		var resolvedHistory, pipelineStateRows int
		if err := pool.QueryRow(ctx, `
			SELECT
				(SELECT COUNT(*) FROM screentest_history WHERE datacenter_node_id IS NOT NULL),
				(SELECT COUNT(*) FROM screentest_pipeline_node_state)
		`).Scan(&resolvedHistory, &pipelineStateRows); err != nil {
			t.Fatalf("failed to check registry-empty behavior: %v", err)
		}
		if resolvedHistory != 0 {
			t.Errorf("expected NULL datacenter_node_id on all history events without registry rows, got %d resolved", resolvedHistory)
		}
		if pipelineStateRows != 0 {
			t.Errorf("expected no pipeline node state without registry rows, got %d", pipelineStateRows)
		}
	})

	t.Run("ReseedingPreservesIndexerRows", func(t *testing.T) {
		ctx := t.Context()
		pool := dbtest.NewMaestroTestDB(t)

		if _, err := PrepopulateDB(ctx, pool, "empty-cluster"); err != nil {
			t.Fatalf("PrepopulateDB() failed: %v", err)
		}

		// A row the temporal indexer wrote for a real screen test: production
		// workflow_type, same workflow ID prefix as seeded runs.
		if _, err := pool.Exec(ctx, `
			INSERT INTO temporal_runs (tenant_uuid, workflow_id, run_id, workflow_type, status, started_at)
			VALUES ($1, 'screen-test-real-run', 'real-run-id', 'screen_test_orchestration', 'COMPLETED', NOW())
		`, tenant.DefaultTenantUUID); err != nil {
			t.Fatalf("failed to insert indexer row: %v", err)
		}

		// A row the script indexer wrote for a real screen test: bare prefix,
		// so the seeded-anchor cleanup must leave it alone.
		if _, err := pool.Exec(ctx, `
			INSERT INTO script_workflow_runs (tenant_uuid, workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version)
			VALUES ($1, 'screen-test-real-run', 'real-run-id', 'screen_test_v2.star', 'real', NOW(), 'COMPLETED', 1)
		`, tenant.DefaultTenantUUID); err != nil {
			t.Fatalf("failed to insert indexed script run: %v", err)
		}

		if _, err := PrepopulateDB(ctx, pool, "empty-cluster"); err != nil {
			t.Fatalf("re-seeding failed: %v", err)
		}

		var indexerRows, seededRows int
		if err := pool.QueryRow(ctx, `
			SELECT
				COUNT(*) FILTER (WHERE workflow_type = 'screen_test_orchestration'),
				COUNT(*) FILTER (WHERE workflow_id LIKE $1)
			FROM temporal_runs
		`, seedWorkflowIDPrefix+"%").Scan(&indexerRows, &seededRows); err != nil {
			t.Fatalf("failed to count temporal_runs: %v", err)
		}
		if indexerRows != 1 {
			t.Errorf("re-seeding must preserve indexer rows for real screen tests, got %d", indexerRows)
		}
		if seededRows != 2 {
			t.Errorf("expected exactly the fresh seed's 2 temporal_runs rows after re-seeding, got %d", seededRows)
		}

		// script_workflow_runs is shared with the script indexer too; the
		// seeded pipeline anchor must not accumulate across re-seeds, and
		// indexed rows for real runs must survive.
		var seededScriptRuns, indexedScriptRuns int
		if err := pool.QueryRow(ctx, `
			SELECT
				COUNT(*) FILTER (WHERE workflow_id LIKE $1),
				COUNT(*) FILTER (WHERE workflow_id = 'screen-test-real-run')
			FROM script_workflow_runs
		`, seedWorkflowIDPrefix+"%").Scan(&seededScriptRuns, &indexedScriptRuns); err != nil {
			t.Fatalf("failed to count script_workflow_runs: %v", err)
		}
		if seededScriptRuns != 1 {
			t.Errorf("expected exactly the fresh seed's script_workflow_runs anchor after re-seeding, got %d", seededScriptRuns)
		}
		if indexedScriptRuns != 1 {
			t.Errorf("re-seeding must preserve script_workflow_runs rows for real screen tests, got %d", indexedScriptRuns)
		}
	})

	t.Run("WritesRowsUnderCallerTenant", func(t *testing.T) {
		ctx := t.Context()
		pool := dbtest.NewMaestroTestDB(t)

		tenantUUID := uuid.New()
		if _, err := PrepopulateDB(ctxWithTenantUUID(tenantUUID), pool, "empty-cluster"); err != nil {
			t.Fatalf("PrepopulateDB() failed: %v", err)
		}

		for _, table := range []string{"screentest_runs", "screentest_runs_nodes", "screentest_tags", "screentest_run_tag"} {
			var total, owned int
			if err := pool.QueryRow(ctx, fmt.Sprintf(
				`SELECT COUNT(*), COUNT(*) FILTER (WHERE tenant_uuid = $1) FROM %s`, table),
				tenantUUID).Scan(&total, &owned); err != nil {
				t.Fatalf("count %s: %v", table, err)
			}
			if total == 0 {
				t.Errorf("%s: no rows seeded", table)
			}
			if owned != total {
				t.Errorf("%s: %d of %d rows owned by caller tenant", table, owned, total)
			}
		}
	})
}

// TestSeedRegistryCategoriesAreTaxonomyMembers pins the seed registry to the
// uppercase taxonomy. The canonical constants live in the screentest package,
// which imports results, so the set is restated here as a fixture.
func TestSeedRegistryCategoriesAreTaxonomyMembers(t *testing.T) {
	taxonomy := map[string]struct{}{
		"GPU": {}, "NETWORK": {}, "MEMORY": {}, "HEALTH": {},
		"INFRASTRUCTURE": {}, "SOFTWARE": {}, "UNKNOWN": {},
	}
	for name, data := range syntheticFailureDataRegistry {
		if _, ok := taxonomy[data.category]; !ok {
			t.Errorf("seed registry %q category %q is not an uppercase taxonomy member", name, data.category)
		}
	}
	if fallback, _ := categorizeFailure("no-such-test"); fallback != "UNKNOWN" {
		t.Errorf("categorizeFailure fallback = %q, want UNKNOWN", fallback)
	}
}
