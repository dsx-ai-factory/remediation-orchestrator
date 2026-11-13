// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	maxSeedRacks        = 3
	maxSeedNodesPerRack = 18
)

// seedWorkflowIDPrefix marks every seeded workflow ID. Real screen tests use
// the bare "screen-test-" prefix, so re-seeding can delete exactly its own
// temporal_runs rows by ID (the same convention the ui-test fixtures use).
const seedWorkflowIDPrefix = "ti-screen-test-"

// fallbackHostnames span three racks so every domain scenario seeds even on a
// fresh database with no slurm_nodes rows — the very state the seeder exists
// for. Rack 1 must keep at least ten nodes for the SNST failure indexes.
var fallbackHostnames = []string{
	"gpu-rack-b001-T09", "gpu-rack-b001-T10", "gpu-rack-b001-T11", "gpu-rack-b001-T12", "gpu-rack-b001-T13",
	"gpu-rack-b001-T14", "gpu-rack-b001-T15", "gpu-rack-b001-T16", "gpu-rack-b001-T17", "gpu-rack-b001-T18",
	"gpu-rack-b002-T09", "gpu-rack-b002-T10", "gpu-rack-b002-T11", "gpu-rack-b002-T12", "gpu-rack-b002-T13",
	"gpu-rack-b002-T14", "gpu-rack-b002-T15", "gpu-rack-b002-T16", "gpu-rack-b002-T17", "gpu-rack-b002-T18",
	"gpu-rack-b003-T09", "gpu-rack-b003-T10", "gpu-rack-b003-T11", "gpu-rack-b003-T12", "gpu-rack-b003-T13",
	"gpu-rack-b003-T14", "gpu-rack-b003-T15", "gpu-rack-b003-T16", "gpu-rack-b003-T17", "gpu-rack-b003-T18",
}

// snstSeedTest describes one seeded SNST result. It mirrors production where
// several rows share a test_name (nvssvt's subtests all record as "nvssvt", and
// healthcheck runs at the start and end of the phase) and are distinguished only
// by their artifact path's logs-<dir> segment. registryKey looks up synthetic
// failure data, which is still keyed per subtest.
type snstSeedTest struct {
	name        string // recorded test_name (collapsed, e.g. "nvssvt")
	registryKey string // syntheticFailureDataRegistry key (per subtest)
	artifactDir string // logs-<artifactDir>/results.json path segment
}

var snstSeedTests = []snstSeedTest{
	{"dcgmi", "dcgmi", "dcgmi"},
	{"healthcheck", "healthcheck", "healthcheck"},
	{"nemotron", "nemotron", "nemotron"},
	{"nvssvt", "nvssvt_stream", "nvssvt_stream"},
	{"nvssvt", "nvssvt_nccl", "nvssvt_nccl"},
	{"nvssvt", "nvssvt_nvbandwidth", "nvssvt_nvbandwidth"},
	{"nvssvt", "nvssvt_cublas", "nvssvt_cublas"},
	{"nvssvt", "nvssvt_dgemm", "nvssvt_dgemm"},
	{"nvssvt", "nvssvt_fio", "nvssvt_fio"},
	{"nvssvt", "nvssvt_fma", "nvssvt_fma"},
	{"nvssvt", "nvssvt_l1l3", "nvssvt_l1l3"},
	{"nvssvt", "nvssvt_multichase", "nvssvt_multichase"},
	{"single_node_nccl", "single_node_nccl", "single_node_nccl"},
	{"single_node_nccl_loopback", "single_node_nccl_loopback", "single_node_nccl_loopback"},
	{"healthcheck", "healthcheck", "healthcheck"}, // runs again at end of phase (same name/artifact as in production)
}

var (
	mnstTestNames = []string{"multinccl", "multiperf"}
	mrstTestNames = []string{"multirack_nccl", "multirack_perf"}
	wlstTestNames = []string{"nemo_pretrain", "workload_perf"}
)

// PrepopulateDB generates production-accurate screentest result data with proper
// parent-child workflow relationships. Each orchestration run creates:
//   - Phase 1 (SNST): one child workflow per node, 15 test runs each
//     (nvssvt records 9 same-named subtest rows and healthcheck runs twice)
//   - Phase 2 (MNST): one child workflow for all nodes, 2 tests
//   - Optional MRST/WLST phases: one child workflow for all nodes, 2 tests
//   - Trailing Housekeeping and Collection phases: no groups, no results
//
// This mirrors real production data where each group gets a unique child run_id
// from ExecuteChildWorkflow, which is critical for the history bridge queries
// (GetSummariesForWorkflow CTE, GetSummaryGroupContext).
//
// The seeded nodes span up to three racks (domains), each modeling a different
// pipeline stage: rack 1 failed at MNST (a recent run plus a 3-day-old retry
// with SNST failures), rack 2 is fully green through WLST, and rack 3 is
// mid-run with MRST still RUNNING (backed by temporal_runs rows so status
// queries keep treating it as running). Each rack also gets touchless-pipeline
// node state so the Healthy columns render. Racks the cluster doesn't have are
// skipped. Returns the number of runs created.
func PrepopulateDB(ctx context.Context, pool *pgxpool.Pool, clusterID string) (int, error) {
	nodeHostnames, err := getNodeHostnames(ctx, pool, clusterID)
	if err != nil {
		return 0, err
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to begin transaction: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	tablesToClear := []string{
		"screentest_history",
		"screentest_node_health",
		"screentest_pipeline_node_state",
		"screentest_pipeline_node_transitions",
		"screentest_pipeline_runs",
		"screentest_test_failures",
		"screentest_run_results_nodes",
		"screentest_run_results",
		"screentest_run_summaries",
		"screentest_runs_nodes",
		"screentest_run_tag",
		"screentest_runs",
		"screentest_tags",
	}
	if _, err = tx.Exec(ctx, fmt.Sprintf("TRUNCATE TABLE %s RESTART IDENTITY CASCADE", strings.Join(tablesToClear, ", "))); err != nil {
		return 0, fmt.Errorf("failed to clear tables: %w", err)
	}

	// temporal_runs and script_workflow_runs are shared with the indexers, so
	// only remove rows from prior seed runs: only seeded workflow IDs carry
	// the ti- prefix. Real screen tests use the bare screen-test- prefix and
	// stay indexed in a long-lived local database.
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	for _, sharedTable := range []string{"temporal_runs", "script_workflow_runs"} {
		if _, err = tx.Exec(ctx,
			fmt.Sprintf("DELETE FROM %s WHERE tenant_uuid = @tenant_uuid AND workflow_id LIKE @seed_prefix", sharedTable),
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "seed_prefix": seedWorkflowIDPrefix + "%"}); err != nil {
			return 0, fmt.Errorf("failed to clear seeded rows from %s: %w", sharedTable, err)
		}
	}

	store := NewStore(pool, nil)
	now := time.Now()

	racks := groupHostnamesByRack(nodeHostnames)

	orchestrations := []orchestrationSeed{
		// Rack 1: failed at the MNST gate — a recent run plus an older retry
		// whose SNST failures are superseded by the recent run's passes.
		{
			rack:          0,
			timestamp:     now.Add(-6 * time.Hour),
			tags:          []string{"snst", "retry", "smoke"},
			snstFailNodes: map[int][]string{},
			mnstFailed:    true,
		},
		{
			rack:      0,
			timestamp: now.Add(-3 * 24 * time.Hour),
			tags:      []string{"pre-release", "canary"},
			snstFailNodes: map[int][]string{
				1: {"single_node_nccl_loopback"},
				4: {"nvssvt_nccl", "healthcheck"},
				6: {"dcgmi"},
				9: {"single_node_nccl"},
			},
			mnstFailed: true,
		},
		// Rack 2: fully green — every gate through WLST completed.
		{
			rack:          1,
			timestamp:     now.Add(-26 * time.Hour),
			tags:          []string{"full-pipeline"},
			snstFailNodes: map[int][]string{},
			mrstOutcome:   "PASSED",
			wlstOutcome:   "PASSED",
		},
		// Rack 3: mid-run — SNST and MNST passed, MRST still executing
		// (phase offsets put MRST at timestamp+3h, one hour ago).
		{
			rack:          2,
			timestamp:     now.Add(-4 * time.Hour),
			tags:          []string{"in-progress"},
			snstFailNodes: map[int][]string{},
			mrstOutcome:   "RUNNING",
			inProgress:    true,
		},
	}

	runsCreated := 0
	for orchIdx, orch := range orchestrations {
		if orch.rack >= len(racks) {
			continue
		}
		count, seedErr := seedOrchestration(ctx, tx, store, seedOrchestrationParams{
			orchIdx:       orchIdx,
			nodeHostnames: racks[orch.rack],
			orch:          orch,
		})
		if seedErr != nil {
			return 0, fmt.Errorf("failed to seed orchestration %d: %w", orchIdx, seedErr)
		}
		runsCreated += count
	}

	// The touchless pipeline's node-state projection (production: the pipeline
	// records a transition whenever a node moves through a gate) feeds the
	// Healthy columns. Rack 1 mirrors its MNST trouble — most nodes failed the
	// gate, one routed to breakfix, one never seen by the pipeline — rack 2
	// graduated to the healthy reservation, and rack 3 is still testing.
	pipelineRunID, err := seedPipelineRun(ctx, tx, now)
	if err != nil {
		return 0, fmt.Errorf("failed to seed pipeline run: %w", err)
	}
	// Production PHASE_STARTED projections always attribute the running test
	// (the touchless UI derives runtimes by joining screentest_runs on it);
	// the in-progress rack's orchestration is by construction the only
	// RUNNING seeded run.
	var inProgressRunID string
	if len(racks) > 2 {
		if err = tx.QueryRow(ctx,
			"SELECT run_id FROM screentest_runs WHERE tenant_uuid = @tenant_uuid AND status = 'RUNNING'",
			pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&inProgressRunID); err != nil {
			return 0, fmt.Errorf("failed to resolve in-progress run for pipeline attribution: %w", err)
		}
	}
	rackPipelineStates := []rackPipelineSeed{
		{
			rack: 0, transition: "PHASE_FAILED", phase: "MNST", status: "FAILED", nextStep: "MNST",
			reason: "multinccl failed with exit code: 1", breakfixNodes: []int{1}, missingNodes: []int{0},
		},
		{
			rack: 1, transition: "MOVED_TO_HEALTHY", phase: "NONE", status: "PASSED", nextStep: "NONE",
			reason: "passed all screen test gates",
		},
		{
			rack: 2, transition: "PHASE_STARTED", phase: "MRST", status: "IN_PROGRESS", nextStep: "MRST",
			reason: "multi rack screen test started", testWorkflowName: "multi_rack_screen_test",
			orchestrationRunID: inProgressRunID,
		},
	}
	for _, state := range rackPipelineStates {
		if state.rack >= len(racks) {
			continue
		}
		if err = seedRackPipelineState(ctx, tx, pipelineRunID, racks[state.rack], state, now); err != nil {
			return 0, fmt.Errorf("failed to seed pipeline state for rack %d: %w", state.rack, err)
		}
	}

	if err = tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("failed to commit transaction: %w", err)
	}
	committed = true

	return runsCreated, nil
}

// getNodeHostnames fetches GPU node hostnames from slurm_nodes for the given cluster,
// falling back to hardcoded NVL72 hostnames if none are found. Caps at three
// racks' of 18 nodes so each domain scenario gets its own rack while
// individual reports stay at a realistic single-rack scale.
func getNodeHostnames(ctx context.Context, pool *pgxpool.Pool, clusterID string) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT node_id
		FROM slurm_nodes
		WHERE cluster_id = $1
		  AND (node_id ~ '^gpu1?-'
		    OR node_id LIKE 'pool01-%'
		    OR node_id LIKE 'nvl%')
		ORDER BY node_id
	`, clusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to query slurm_nodes: %w", err)
	}
	defer rows.Close()
	nodeHostnames, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("error collecting node hostnames: %w", err)
	}

	if len(nodeHostnames) == 0 {
		nodeHostnames = fallbackHostnames
	}

	// Three racks' worth so the domain scenarios each get their own rack while
	// individual reports stay at a realistic single-rack scale.
	const maxSeedNodes = maxSeedRacks * maxSeedNodesPerRack
	if len(nodeHostnames) > maxSeedNodes {
		nodeHostnames = nodeHostnames[:maxSeedNodes]
	}

	return nodeHostnames, nil
}

// groupHostnamesByRack buckets hostnames by their rack prefix (the part before
// "-T", e.g. gpu-rack-a001 for gpu-rack-a001-T05), preserving input order. Hostnames
// without a rack marker share a single bucket, so non-NVL clusters degrade to
// one rack and only the first scenario applies. Each bucket is capped at the
// single-rack report size so ordinary hostnames do not inflate legacy reports.
func groupHostnamesByRack(hostnames []string) [][]string {
	var racks [][]string
	rackIdx := make(map[string]int)
	for _, hostname := range hostnames {
		prefix, _, found := strings.Cut(hostname, "-T")
		if !found {
			prefix = ""
		}
		idx, ok := rackIdx[prefix]
		if !ok {
			idx = len(racks)
			rackIdx[prefix] = idx
			racks = append(racks, nil)
		}
		if len(racks[idx]) < maxSeedNodesPerRack {
			racks[idx] = append(racks[idx], hostname)
		}
	}
	return racks
}

// nodeSelectionJSON mirrors screentest.NodeSelectionConfig for JSON marshaling.
// We can't import the parent screentest package from this child package (circular dep).
type nodeSelectionJSON struct {
	ExplicitNodes []string `json:"explicit_nodes"`
}

// mustMarshalJSON marshals v to a JSON string, panicking on failure.
// Safe to use for simple structs with known-serializable fields.
func mustMarshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("seed: json.Marshal failed: %v", err))
	}
	return string(b)
}

type orchestrationSeed struct {
	rack          int // index into the seeded rack groups; skipped if the cluster has fewer racks
	timestamp     time.Time
	tags          []string
	snstFailNodes map[int][]string // nodeIndex -> failed test names
	mnstFailed    bool
	mrstOutcome   string // "", "PASSED", "FAILED", or "RUNNING"; "" skips the phase
	wlstOutcome   string // same semantics as mrstOutcome
	inProgress    bool   // orchestration still executing: no end event, no bookkeeping phases
}

type seedOrchestrationParams struct {
	orchIdx       int
	nodeHostnames []string
	orch          orchestrationSeed
}

// seedOrchestration creates one complete orchestration run with SNST, MNST,
// Housekeeping, and Collection phases, plus all associated history events.
func seedOrchestration(ctx context.Context, tx pgx.Tx, store *Store, p seedOrchestrationParams) (int, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	parentRunID := uuid.New().String()
	parentWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"screen_test_v2.star-screen_test_screentest_sequence-%d", p.orch.timestamp.Unix())
	orchestrationID := int64(1000000 + p.orchIdx)

	runStatus := "COMPLETED"
	if p.orch.inProgress {
		runStatus = "RUNNING"
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO screentest_runs (
			tenant_uuid, workflow_id, run_id, script_name, entrypoint_name,
			node_selection, max_parallel_tests, status, created_at, updated_at
		) VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, @entrypoint_name,
			@node_selection, @max_parallel_tests, @status, @created_at, @updated_at)
	`, pgx.NamedArgs{
		"tenant_uuid":        tenantUUID,
		"workflow_id":        parentWorkflowID,
		"run_id":             parentRunID,
		"script_name":        "screen_test_v2.star",
		"entrypoint_name":    "screentest_sequence",
		"node_selection":     mustMarshalJSON(nodeSelectionJSON{ExplicitNodes: p.nodeHostnames}),
		"max_parallel_tests": 4,
		"status":             runStatus,
		"created_at":         p.orch.timestamp,
		"updated_at":         p.orch.timestamp,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to insert screentest_run: %w", err)
	}

	for _, hostname := range p.nodeHostnames {
		if _, err = tx.Exec(ctx, `
			INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname)
			VALUES (@tenant_uuid, @run_id, @hostname)
		`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": parentRunID, "hostname": hostname}); err != nil {
			return 0, fmt.Errorf("failed to insert screentest_runs_nodes: %w", err)
		}
	}

	if _, err = tx.Exec(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, value)
		SELECT @tenant_uuid, UNNEST(@tags::text[])
		ON CONFLICT (tenant_uuid, value) DO NOTHING
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "tags": p.orch.tags}); err != nil {
		return 0, fmt.Errorf("failed to insert tags: %w", err)
	}
	for _, tagValue := range p.orch.tags {
		if _, err = tx.Exec(ctx, `
			INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
			SELECT @tenant_uuid, @run_id, id FROM screentest_tags
			WHERE tenant_uuid = @tenant_uuid AND value = @value
			ON CONFLICT (tenant_uuid, run_id, tag_id) DO NOTHING
		`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": parentRunID, "value": tagValue}); err != nil {
			return 0, fmt.Errorf("failed to link run tag: %w", err)
		}
	}

	if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      p.orch.timestamp,
		orchestrationID: orchestrationID,
		entityType:      "orchestration",
		testKind:        "screentest_sequence",
		eventType:       "RUNNING",
		workflowID:      parentWorkflowID,
		runID:           parentRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert orchestration RUNNING: %w", err)
	}

	if p.orch.inProgress {
		// Status queries only keep a RUNNING event as running while Temporal
		// reports the workflow active; without this row it degrades to UNKNOWN.
		if err = insertSeedTemporalRun(ctx, tx, parentWorkflowID, parentRunID, p.orch.timestamp); err != nil {
			return 0, fmt.Errorf("failed to insert orchestration temporal run: %w", err)
		}
	}

	runsCreated := 1

	snstCount, err := seedSNSTPhase(ctx, tx, store, seedPhaseParams{
		orchestrationID: orchestrationID,
		nodeHostnames:   p.nodeHostnames,
		baseTimestamp:   p.orch.timestamp,
		failNodes:       p.orch.snstFailNodes,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to seed SNST phase: %w", err)
	}
	runsCreated += snstCount

	mnstFailedTest := ""
	if p.orch.mnstFailed {
		mnstFailedTest = mnstTestNames[0]
	}
	mnstCount, err := seedMultiNodePhase(ctx, tx, store, multiNodePhaseSeed{
		orchestrationID: orchestrationID,
		nodeHostnames:   p.nodeHostnames,
		baseTimestamp:   p.orch.timestamp.Add(2 * time.Hour),
		phaseNum:        2,
		phaseName:       "MNST",
		childEntrypoint: "multinode_validation",
		testNames:       mnstTestNames,
		failedTest:      mnstFailedTest,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to seed MNST phase: %w", err)
	}
	runsCreated += mnstCount

	nextPhaseNum := 3
	for _, gate := range []struct {
		outcome         string
		phaseName       string
		childEntrypoint string
		testNames       []string
	}{
		{p.orch.mrstOutcome, "MRST", "multirack_validation", mrstTestNames},
		{p.orch.wlstOutcome, "WLST", "workload_validation", wlstTestNames},
	} {
		if gate.outcome == "" {
			continue
		}
		failedTest := ""
		if gate.outcome == "FAILED" {
			failedTest = gate.testNames[0]
		}
		count, gateErr := seedMultiNodePhase(ctx, tx, store, multiNodePhaseSeed{
			orchestrationID: orchestrationID,
			nodeHostnames:   p.nodeHostnames,
			baseTimestamp:   p.orch.timestamp.Add(time.Duration(nextPhaseNum) * time.Hour),
			phaseNum:        nextPhaseNum,
			phaseName:       gate.phaseName,
			childEntrypoint: gate.childEntrypoint,
			testNames:       gate.testNames,
			failedTest:      failedTest,
			running:         gate.outcome == "RUNNING",
		})
		if gateErr != nil {
			return 0, fmt.Errorf("failed to seed %s phase: %w", gate.phaseName, gateErr)
		}
		runsCreated += count
		nextPhaseNum++
	}

	if p.orch.inProgress {
		return runsCreated, nil
	}

	for _, ph := range []struct {
		num  int
		name string
	}{{nextPhaseNum, "Housekeeping"}, {nextPhaseNum + 1, "Collection"}} {
		phaseNum := ph.num
		phaseName := ph.name
		phaseTime := p.orch.timestamp.Add(time.Duration(ph.num) * time.Hour)
		phaseRunID := uuid.New().String()
		phaseWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"phase-%d-%d", phaseNum, phaseTime.UnixNano())
		for evtIdx, evtType := range []string{"RUNNING", "PASSED"} {
			if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
				occurredAt:      phaseTime.Add(time.Duration(evtIdx) * time.Second),
				orchestrationID: orchestrationID,
				phaseNumber:     &phaseNum,
				phaseName:       &phaseName,
				entityType:      "phase",
				testKind:        phaseName,
				eventType:       evtType,
				workflowID:      phaseWorkflowID,
				runID:           phaseRunID,
			}); err != nil {
				return 0, fmt.Errorf("failed to insert %s phase event: %w", phaseName, err)
			}
		}
	}

	orchEndEventType := "PASSED"
	if p.orch.mnstFailed || len(p.orch.snstFailNodes) > 0 ||
		p.orch.mrstOutcome == "FAILED" || p.orch.wlstOutcome == "FAILED" {
		orchEndEventType = "FAILED"
	}
	// Production writes the parent's terminal event only after every phase has
	// finished, so it must land after Collection's PASSED (Collection start +1s).
	orchEndTime := p.orch.timestamp.Add(time.Duration(nextPhaseNum+1)*time.Hour + 2*time.Second)
	if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      orchEndTime,
		orchestrationID: orchestrationID,
		entityType:      "orchestration",
		testKind:        "screentest_sequence",
		eventType:       orchEndEventType,
		workflowID:      parentWorkflowID,
		runID:           parentRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert orchestration end: %w", err)
	}

	return runsCreated, nil
}

type seedPhaseParams struct {
	orchestrationID int64
	nodeHostnames   []string
	baseTimestamp   time.Time
	failNodes       map[int][]string // SNST: nodeIndex -> failed test names
}

// seedSNSTPhase creates one child workflow per node, each with 15 SNST test results.
func seedSNSTPhase(ctx context.Context, tx pgx.Tx, store *Store, p seedPhaseParams) (int, error) {
	phaseNum := 1
	phaseName := "SNST"
	phaseRunID := uuid.New().String()
	phaseWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"phase-%d-%d", phaseNum, p.baseTimestamp.UnixNano())
	if len(p.nodeHostnames) == 0 {
		return 0, fmt.Errorf("cannot seed SNST phase without nodes")
	}

	phaseOutcome := "PASSED"
	if len(p.failNodes) > 0 {
		phaseOutcome = "FAILED"
	}

	if err := insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      p.baseTimestamp,
		orchestrationID: p.orchestrationID,
		phaseNumber:     &phaseNum,
		phaseName:       &phaseName,
		entityType:      "phase",
		testKind:        "SNST",
		eventType:       "RUNNING",
		workflowID:      phaseWorkflowID,
		runID:           phaseRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert SNST phase RUNNING event: %w", err)
	}

	runsCreated := 0
	var latestGroupEnd time.Time
	for nodeIdx, hostname := range p.nodeHostnames {
		childRunID := uuid.New().String()
		childWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"screen_test_v2.star-single_node_validation-%s", uuid.New().String()[:8])
		groupID := fmt.Sprintf("snst-group-%d", nodeIdx)
		nodeStart := p.baseTimestamp.Add(time.Duration(nodeIdx) * time.Minute)

		failedTestNames := p.failNodes[nodeIdx]
		nodeOverallPassed := len(failedTestNames) == 0

		nodeEventType := "PASSED"
		if !nodeOverallPassed {
			nodeEventType = "FAILED"
		}

		failSet := make(map[string]bool)
		for _, name := range failedTestNames {
			failSet[name] = true
		}

		parsedTests := buildSNSTTests(nodeStart, hostname, failSet)
		lastTestEnd, err := latestTestEndTime(parsedTests)
		if err != nil {
			return 0, fmt.Errorf("failed to calculate SNST completion for %s: %w", hostname, err)
		}
		groupEnd := lastTestEnd.Add(time.Second)

		hostnameCopy := hostname
		groupIDCopy := groupID
		if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
			occurredAt:      nodeStart,
			orchestrationID: p.orchestrationID,
			phaseNumber:     &phaseNum,
			phaseName:       &phaseName,
			groupID:         &groupIDCopy,
			hostname:        &hostnameCopy,
			entityType:      "group",
			testKind:        "SNST",
			eventType:       "RUNNING",
			workflowID:      childWorkflowID,
			runID:           childRunID,
		}); err != nil {
			return 0, fmt.Errorf("failed to insert SNST group RUNNING event for %s: %w", hostname, err)
		}

		// Derive counts from the actual results (which include nvssvt's subtests and
		// the start/end healthcheck runs) so the summary total reconciles with the
		// per-test report.
		totalTests := len(parsedTests)
		failedCount := 0
		for _, t := range parsedTests {
			if t.Status == StatusFailed {
				failedCount++
			}
		}
		passedCount := totalTests - failedCount

		summaryID, err := store.upsertSummary(ctx, tx, &parser.ParsedSummary{
			RunID:         childRunID,
			TestTimestamp: nodeStart,
			SchemaVersion: "1.0.2",
			TestType:      TestTypeSNST,
			ResultPath:    fmt.Sprintf("s3://maestro/validation/results/results_dir/%s/epoch/combined_results.json", childRunID),
			OverallPassed: nodeOverallPassed,
			TotalTests:    totalTests,
			PassedTests:   passedCount,
			FailedTests:   failedCount,
			SkippedTests:  0,
		}, true)
		if err != nil {
			return 0, fmt.Errorf("failed to insert SNST summary for %s: %w", hostname, err)
		}

		resultIDs, err := store.insertTestResults(ctx, tx, summaryID, parsedTests)
		if err != nil {
			return 0, fmt.Errorf("failed to insert SNST test results for %s: %w", hostname, err)
		}
		if err = store.insertNodesForTestResult(ctx, tx, parsedTests, resultIDs); err != nil {
			return 0, fmt.Errorf("failed to insert SNST result nodes for %s: %w", hostname, err)
		}
		if err = store.insertFailures(ctx, tx, parsedTests, resultIDs); err != nil {
			return 0, fmt.Errorf("failed to insert SNST failures for %s: %w", hostname, err)
		}
		if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
			occurredAt:      groupEnd,
			orchestrationID: p.orchestrationID,
			phaseNumber:     &phaseNum,
			phaseName:       &phaseName,
			groupID:         &groupIDCopy,
			hostname:        &hostnameCopy,
			entityType:      "group",
			testKind:        "SNST",
			eventType:       nodeEventType,
			workflowID:      childWorkflowID,
			runID:           childRunID,
		}); err != nil {
			return 0, fmt.Errorf("failed to insert SNST group terminal event for %s: %w", hostname, err)
		}

		if groupEnd.After(latestGroupEnd) {
			latestGroupEnd = groupEnd
		}
		runsCreated++
	}

	if err := insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      latestGroupEnd.Add(time.Second),
		orchestrationID: p.orchestrationID,
		phaseNumber:     &phaseNum,
		phaseName:       &phaseName,
		entityType:      "phase",
		testKind:        "SNST",
		eventType:       phaseOutcome,
		workflowID:      phaseWorkflowID,
		runID:           phaseRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert SNST phase terminal event: %w", err)
	}

	return runsCreated, nil
}

// multiNodePhaseSeed describes one multi-node phase (MNST, MRST, WLST): a
// single child workflow spanning all nodes.
type multiNodePhaseSeed struct {
	orchestrationID int64
	nodeHostnames   []string
	baseTimestamp   time.Time
	phaseNum        int
	phaseName       string   // phase name, test_kind, and summary test_type ("MNST", "MRST", "WLST")
	childEntrypoint string   // child workflow entrypoint segment, e.g. "multinode_validation"
	testNames       []string // per-phase result test names
	failedTest      string   // name of the failing test; "" = all pass
	running         bool     // phase still executing: RUNNING events only, no parsed results yet
}

// seedMultiNodePhase creates one child workflow for all nodes with the phase's
// test results, returning the created run count. A still-running phase gets an
// active temporal_runs row instead of parsed results.
func seedMultiNodePhase(ctx context.Context, tx pgx.Tx, store *Store, p multiNodePhaseSeed) (int, error) {
	phaseNum := p.phaseNum
	phaseName := p.phaseName
	phaseRunID := uuid.New().String()
	phaseWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"phase-%d-%d", phaseNum, p.baseTimestamp.UnixNano())
	childRunID := uuid.New().String()
	childWorkflowID := fmt.Sprintf(seedWorkflowIDPrefix+"screen_test_v2.star-%s-%s", p.childEntrypoint, uuid.New().String()[:8])
	groupID := fmt.Sprintf("%s-group-0", strings.ToLower(phaseName))

	endEvent := "PASSED"
	if p.failedTest != "" {
		endEvent = "FAILED"
	}
	if err := insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      p.baseTimestamp,
		orchestrationID: p.orchestrationID,
		phaseNumber:     &phaseNum,
		phaseName:       &phaseName,
		entityType:      "phase",
		testKind:        phaseName,
		eventType:       "RUNNING",
		workflowID:      phaseWorkflowID,
		runID:           phaseRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert %s phase RUNNING event: %w", phaseName, err)
	}

	groupIDCopy := groupID
	for _, hostname := range p.nodeHostnames {
		hostnameCopy := hostname
		if err := insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
			occurredAt:      p.baseTimestamp,
			orchestrationID: p.orchestrationID,
			phaseNumber:     &phaseNum,
			phaseName:       &phaseName,
			groupID:         &groupIDCopy,
			hostname:        &hostnameCopy,
			entityType:      "group",
			testKind:        phaseName,
			eventType:       "RUNNING",
			workflowID:      childWorkflowID,
			runID:           childRunID,
		}); err != nil {
			return 0, fmt.Errorf("failed to insert %s group RUNNING event for %s: %w", phaseName, hostname, err)
		}
	}

	if p.running {
		// Nothing has been parsed yet in production while the phase executes,
		// and without an active temporal_runs row status queries would degrade
		// the RUNNING events to UNKNOWN.
		if err := insertSeedTemporalRun(ctx, tx, childWorkflowID, childRunID, p.baseTimestamp); err != nil {
			return 0, fmt.Errorf("failed to insert %s temporal run: %w", phaseName, err)
		}
		return 1, nil
	}

	parsedTests := buildMultiNodeTests(p.baseTimestamp, p.nodeHostnames, p.testNames, p.failedTest)
	lastTestEnd, err := latestTestEndTime(parsedTests)
	if err != nil {
		return 0, fmt.Errorf("failed to calculate %s completion: %w", phaseName, err)
	}

	totalTests := len(parsedTests)
	failedCount := 0
	if p.failedTest != "" {
		failedCount = 1
	}
	passedCount := totalTests - failedCount

	summaryID, err := store.upsertSummary(ctx, tx, &parser.ParsedSummary{
		RunID:         childRunID,
		TestTimestamp: p.baseTimestamp,
		SchemaVersion: "1.0.2",
		TestType:      phaseName,
		ResultPath:    fmt.Sprintf("s3://maestro/validation/results/results_dir/%s/epoch/combined_results.json", childRunID),
		OverallPassed: p.failedTest == "",
		TotalTests:    totalTests,
		PassedTests:   passedCount,
		FailedTests:   failedCount,
		SkippedTests:  0,
	}, true)
	if err != nil {
		return 0, fmt.Errorf("failed to insert %s summary: %w", phaseName, err)
	}

	resultIDs, err := store.insertTestResults(ctx, tx, summaryID, parsedTests)
	if err != nil {
		return 0, fmt.Errorf("failed to insert %s test results: %w", phaseName, err)
	}
	if err = store.insertNodesForTestResult(ctx, tx, parsedTests, resultIDs); err != nil {
		return 0, fmt.Errorf("failed to insert %s result nodes: %w", phaseName, err)
	}
	if err = store.insertFailures(ctx, tx, parsedTests, resultIDs); err != nil {
		return 0, fmt.Errorf("failed to insert %s failures: %w", phaseName, err)
	}

	groupEnd := lastTestEnd.Add(time.Second)
	for _, hostname := range p.nodeHostnames {
		hostnameCopy := hostname
		if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
			occurredAt:      groupEnd,
			orchestrationID: p.orchestrationID,
			phaseNumber:     &phaseNum,
			phaseName:       &phaseName,
			groupID:         &groupIDCopy,
			hostname:        &hostnameCopy,
			entityType:      "group",
			testKind:        phaseName,
			eventType:       endEvent,
			workflowID:      childWorkflowID,
			runID:           childRunID,
		}); err != nil {
			return 0, fmt.Errorf("failed to insert %s group terminal event for %s: %w", phaseName, hostname, err)
		}
	}

	if err = insertSeedHistoryEvent(ctx, tx, fakeHistoryEvent{
		occurredAt:      groupEnd.Add(time.Second),
		orchestrationID: p.orchestrationID,
		phaseNumber:     &phaseNum,
		phaseName:       &phaseName,
		entityType:      "phase",
		testKind:        phaseName,
		eventType:       endEvent,
		workflowID:      phaseWorkflowID,
		runID:           phaseRunID,
	}); err != nil {
		return 0, fmt.Errorf("failed to insert %s phase terminal event: %w", phaseName, err)
	}

	return 1, nil
}

// rackPipelineSeed describes one rack's touchless-pipeline state: the
// transition and projection its nodes carry, which node indexes were routed
// to breakfix instead, and which the pipeline has never seen.
type rackPipelineSeed struct {
	rack               int
	transition         string // transition_type the rack's nodes carry
	phase              string // projection current_phase
	status             string // projection current_phase_status
	nextStep           string
	reason             string
	testWorkflowName   string // running test attribution; "" leaves it NULL
	orchestrationRunID string // screentest run attribution; "" leaves it NULL
	breakfixNodes      []int  // node indexes routed to breakfix (ROUTED_TO_BREAKFIX, FAILED)
	missingNodes       []int  // node indexes with no pipeline state at all
}

// seedPipelineRun anchors the seeded pipeline data: a script_workflow_runs row
// (normally written by the script workflow's self-indexing) plus the
// screentest_pipeline_runs row transitions hang off.
func seedPipelineRun(ctx context.Context, tx pgx.Tx, startedAt time.Time) (int64, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var scriptWorkflowRunID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO script_workflow_runs (
			tenant_uuid, workflow_id, run_id, script_name, script_sha256,
			started_at, status, indexed_by_version
		) VALUES (@tenant_uuid, @workflow_id, @run_id, @script_name, 'seed',
			@started_at, 'COMPLETED', 1)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"workflow_id": fmt.Sprintf(seedWorkflowIDPrefix+"%s-%d", pipeline.TouchlessPipelineEntrypointName, startedAt.Unix()),
		"run_id":      uuid.New().String(),
		"script_name": pipeline.TouchlessPipelineScriptName,
		"started_at":  startedAt,
	}).Scan(&scriptWorkflowRunID); err != nil {
		return 0, fmt.Errorf("failed to insert script workflow run: %w", err)
	}

	var pipelineRunID int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO screentest_pipeline_runs (tenant_uuid, script_workflow_run_id, script_name, entrypoint_name)
		VALUES (@tenant_uuid, @script_workflow_run_id, @script_name, @entrypoint_name)
		RETURNING id
	`, pgx.NamedArgs{
		"tenant_uuid":            tenantUUID,
		"script_workflow_run_id": scriptWorkflowRunID,
		"script_name":            pipeline.TouchlessPipelineScriptName,
		"entrypoint_name":        pipeline.TouchlessPipelineEntrypointName,
	}).Scan(&pipelineRunID); err != nil {
		return 0, fmt.Errorf("failed to insert pipeline run: %w", err)
	}
	return pipelineRunID, nil
}

// seedRackPipelineState writes one transition plus its state projection per
// rack node (mirroring apply_node_transition), resolving hostnames to
// datacenter node IDs through the seeded registry. Without registry rows
// nothing is inserted and the Healthy columns render "-".
func seedRackPipelineState(ctx context.Context, tx pgx.Tx, pipelineRunID int64, hostnames []string, state rackPipelineSeed, occurredAt time.Time) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	domainName, _, _ := strings.Cut(hostnames[0], "-T")

	var mainGroup, breakfixGroup []string
	for idx, hostname := range hostnames {
		if slices.Contains(state.missingNodes, idx) {
			continue
		}
		if slices.Contains(state.breakfixNodes, idx) {
			breakfixGroup = append(breakfixGroup, hostname)
			continue
		}
		mainGroup = append(mainGroup, hostname)
	}

	groups := []struct {
		hostnames                               []string
		transition, phase, status, next, reason string
	}{
		{mainGroup, state.transition, state.phase, state.status, state.nextStep, state.reason},
		{
			breakfixGroup, "ROUTED_TO_BREAKFIX", state.phase, "FAILED", "NONE",
			"routed to breakfix after repeated " + state.phase + " failures",
		},
	}
	// Nil pointers land as NULL: only attributed racks carry the running-test
	// columns, matching production where terminal handoffs may lack them.
	var testWorkflowName, orchestrationRunID *string
	if state.testWorkflowName != "" {
		testWorkflowName = &state.testWorkflowName
	}
	if state.orchestrationRunID != "" {
		orchestrationRunID = &state.orchestrationRunID
	}

	for _, group := range groups {
		if len(group.hostnames) == 0 {
			continue
		}
		if _, err := tx.Exec(ctx, `
			WITH inserted AS (
				INSERT INTO screentest_pipeline_node_transitions (
					tenant_uuid, pipeline_run_id, datacenter_node_id, hostname, domain_name,
					transition_type, phase, test_workflow_name, screentest_orchestration_id,
					reason, created_at, script_name, entrypoint_name
				)
				SELECT dn.tenant_uuid, @pipeline_run_id, dn.datacenter_node_id, dn.hostname, @domain_name,
					@transition_type::screentest_pipeline_node_transition_type,
					@phase::text,
					@test_workflow_name, @orchestration_run_id,
					@reason, @occurred_at, @script_name, @entrypoint_name
				FROM datacenter_nodes dn
				WHERE dn.tenant_uuid = @tenant_uuid
				  AND dn.hostname = ANY(@hostnames::text[])
				  AND dn.sync_status = 'current'
				RETURNING tenant_uuid, datacenter_node_id, hostname, id, created_at
			)
			INSERT INTO screentest_pipeline_node_state (
				datacenter_node_id, tenant_uuid, hostname, domain_name,
				current_phase, current_phase_status, next_step,
				current_test_workflow_name, current_screentest_orchestration_id,
				last_transition_id, last_transition_at, script_name, entrypoint_name
			)
			SELECT inserted.datacenter_node_id, inserted.tenant_uuid, inserted.hostname, @domain_name,
				@phase::text,
				@status::screentest_pipeline_phase_status_type,
				@next_step::text,
				@test_workflow_name, @orchestration_run_id,
				inserted.id, inserted.created_at, @script_name, @entrypoint_name
			FROM inserted
		`, pgx.NamedArgs{
			"tenant_uuid":          tenantUUID,
			"pipeline_run_id":      pipelineRunID,
			"domain_name":          domainName,
			"transition_type":      group.transition,
			"phase":                group.phase,
			"status":               group.status,
			"next_step":            group.next,
			"test_workflow_name":   testWorkflowName,
			"orchestration_run_id": orchestrationRunID,
			"reason":               group.reason,
			"occurred_at":          occurredAt,
			"hostnames":            group.hostnames,
			"script_name":          pipeline.TouchlessPipelineScriptName,
			"entrypoint_name":      pipeline.TouchlessPipelineEntrypointName,
		}); err != nil {
			return fmt.Errorf("failed to seed %s pipeline state: %w", group.transition, err)
		}
	}
	return nil
}

// insertSeedTemporalRun registers a seeded workflow as RUNNING in
// temporal_runs, which is normally written by the temporal indexer. Status
// queries treat RUNNING history events without an active temporal_runs row as
// stale (UNKNOWN), so in-flight seed workflows need one. The workflow_type is
// deliberately not a production value: the indexer selects rows by
// workflow_type, so a locally running indexer skips seeded rows instead of
// retry-looping on workflows Temporal has never heard of.
func insertSeedTemporalRun(ctx context.Context, tx pgx.Tx, workflowID, runID string, startedAt time.Time) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := tx.Exec(ctx, `
		INSERT INTO temporal_runs (tenant_uuid, workflow_id, run_id, workflow_type, status, started_at)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'ScriptWorkflow', 'RUNNING', @started_at)
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"workflow_id": workflowID,
		"run_id":      runID,
		"started_at":  startedAt,
	})
	return err
}

func latestTestEndTime(tests []*parser.ParsedTest) (time.Time, error) {
	if len(tests) == 0 {
		return time.Time{}, fmt.Errorf("cannot determine completion time without test results")
	}

	var latest time.Time
	for idx, test := range tests {
		if test == nil {
			return time.Time{}, fmt.Errorf("test result %d is nil", idx)
		}
		if test.EndTime == nil {
			return time.Time{}, fmt.Errorf("test result %d (%s) has no end time", idx, test.TestName)
		}
		if test.EndTime.After(latest) {
			latest = *test.EndTime
		}
	}
	return latest, nil
}

// buildSNSTTests constructs ParsedTest records for a single node's SNST results.
func buildSNSTTests(baseTimestamp time.Time, hostname string, failSet map[string]bool) []*parser.ParsedTest {
	tests := make([]*parser.ParsedTest, 0, len(snstSeedTests))
	for testIdx, spec := range snstSeedTests {
		status := StatusPassed
		var failureReason *string
		if failSet[spec.registryKey] {
			status = StatusFailed
			reason := getFailureReason(spec.registryKey, testIdx)
			failureReason = &reason
		}

		startTime := baseTimestamp.Add(time.Duration(testIdx) * 2 * time.Minute)
		duration := 30.0 + float64(testIdx)*15.5
		endTime := startTime.Add(time.Duration(duration) * time.Second)

		hostStatus := status
		nodes := []parser.ParsedNode{{
			Hostname:   hostname,
			HostStatus: &hostStatus,
		}}

		var failures []parser.ParsedFailure
		if status == StatusFailed && failureReason != nil {
			category, severity := categorizeFailure(spec.registryKey)
			normalizedReason := getNormalizedReason(spec.registryKey)
			rootCause := getLikelyRootCause(spec.registryKey)
			testStep := getTestStep(spec.registryKey, testIdx)
			failures = []parser.ParsedFailure{{
				TestName:         spec.name,
				TestStep:         testStep,
				ErrorMessage:     *failureReason,
				NormalizedReason: &normalizedReason,
				FailureCategory:  &category,
				FailureSeverity:  &severity,
				LikelyRootCause:  &rootCause,
			}}
		}

		tests = append(tests, &parser.ParsedTest{
			TestName:      spec.name,
			ArtifactPath:  fmt.Sprintf("artifacts/logs-%s/results.json", spec.artifactDir),
			Status:        status,
			RetryCount:    0,
			RetryEligible: status == StatusFailed,
			StartTime:     &startTime,
			EndTime:       &endTime,
			Nodes:         nodes,
			Failures:      failures,
		})
	}
	return tests
}

// buildMultiNodeTests constructs ParsedTest records for multi-node test results.
func buildMultiNodeTests(baseTimestamp time.Time, nodeHostnames []string, testNames []string, failedTest string) []*parser.ParsedTest {
	tests := make([]*parser.ParsedTest, 0, len(testNames))
	for testIdx, testName := range testNames {
		status := StatusPassed
		var failureReason *string

		testFailed := testName == failedTest
		if testFailed {
			status = StatusFailed
			reason := "failed with exit code: 1"
			failureReason = &reason
		}

		startTime := baseTimestamp.Add(time.Duration(testIdx) * 30 * time.Minute)
		endTime := startTime.Add(25 * time.Minute)

		nodes := make([]parser.ParsedNode, 0, len(nodeHostnames))
		for _, hostname := range nodeHostnames {
			hs := StatusPassed
			if testFailed {
				hs = StatusFailed
			}
			nodes = append(nodes, parser.ParsedNode{
				Hostname:   hostname,
				HostStatus: &hs,
			})
		}

		var failures []parser.ParsedFailure
		if status == StatusFailed && failureReason != nil {
			category := "NETWORK"
			severity := "critical"
			normalizedReason := "NCCL collective communication failure"
			rootCause := "Network fabric congestion or NVLink/NVSwitch issue"
			failures = []parser.ParsedFailure{{
				TestName:         testName,
				ErrorMessage:     *failureReason,
				NormalizedReason: &normalizedReason,
				FailureCategory:  &category,
				FailureSeverity:  &severity,
				LikelyRootCause:  &rootCause,
			}}
		}

		tests = append(tests, &parser.ParsedTest{
			TestName:      testName,
			ArtifactPath:  fmt.Sprintf("artifacts/logs-%s/results.json", testName),
			Status:        status,
			RetryCount:    0,
			RetryEligible: status == StatusFailed,
			StartTime:     &startTime,
			EndTime:       &endTime,
			Nodes:         nodes,
			Failures:      failures,
		})
	}
	return tests
}

// syntheticFailureData contains all failure-related synthetic data for seeding a single test type.
type syntheticFailureData struct {
	failureReasons   []string // realistic failure messages
	normalizedReason string   // standardized failure category
	category         string   // failure category (gpu, network, memory, health)
	severity         string   // failure severity (critical, high, medium)
	rootCause        string   // likely root cause description
	steps            []string // test step names for multi-step tests
}

// syntheticFailureDataRegistry maps test names to their synthetic failure data for seeding.
var syntheticFailureDataRegistry = map[string]syntheticFailureData{
	"healthcheck": {
		failureReasons:   []string{"GPU 0 failed health check - temperature threshold exceeded", "System memory ECC errors detected", "NVIDIA driver version mismatch"},
		normalizedReason: "GPU health check failure",
		category:         "GPU",
		severity:         "critical",
		rootCause:        "Hardware degradation or driver issue",
	},
	"dcgmi": {
		failureReasons:   []string{"DCGM diagnostic detected GPU memory errors", "GPU 1 failed diagnostic memtest", "Power supply insufficient for GPU workload"},
		normalizedReason: "GPU diagnostic failure",
		category:         "GPU",
		severity:         "critical",
		rootCause:        "GPU memory failure or firmware bug",
		steps:            []string{"hw_drv_gpu_compute_apps", "dgemm", "node_validation"},
	},
	"nemotron": {
		failureReasons:   []string{"Nemotron inference validation failed - output mismatch", "Model loading timeout exceeded"},
		normalizedReason: "Inference validation failure",
		category:         "GPU",
		severity:         "high",
		rootCause:        "GPU compute error during inference",
	},
	"nvssvt_stream": {
		failureReasons:   []string{"Memory bandwidth below expected threshold", "Stream test failed on GPU 2"},
		normalizedReason: "Memory bandwidth degradation",
		category:         "MEMORY",
		severity:         "medium",
		rootCause:        "Memory subsystem performance degradation",
	},
	"nvssvt_nccl": {
		failureReasons:   []string{"NVSSVT NCCL test failed - NVLink bandwidth below threshold", "NVLink topology validation error"},
		normalizedReason: "NVLink communication failure",
		category:         "NETWORK",
		severity:         "high",
		rootCause:        "NVLink hardware degradation or configuration issue",
	},
	"nvssvt_nvbandwidth": {
		failureReasons:   []string{"NVBandwidth test failed - PCIe Gen5 link degraded to Gen4"},
		normalizedReason: "PCIe bandwidth degradation",
		category:         "MEMORY",
		severity:         "medium",
		rootCause:        "PCIe lane degradation",
	},
	"nvssvt_cublas": {
		failureReasons:   []string{"cuBLAS GEMM validation failed - numerical accuracy below threshold"},
		normalizedReason: "Compute accuracy failure",
		category:         "GPU",
		severity:         "high",
		rootCause:        "GPU compute unit error",
	},
	"nvssvt_dgemm": {
		failureReasons:   []string{"DGEMM performance below expected TFLOPS threshold"},
		normalizedReason: "Compute performance degradation",
		category:         "GPU",
		severity:         "medium",
		rootCause:        "GPU thermal throttling",
	},
	"nvssvt_fio": {
		failureReasons:   []string{"FIO storage benchmark failed - IOPS below threshold"},
		normalizedReason: "Storage performance failure",
		category:         "HEALTH",
		severity:         "medium",
		rootCause:        "Storage subsystem degradation",
	},
	"nvssvt_fma": {
		failureReasons:   []string{"FMA test detected computation errors"},
		normalizedReason: "Floating point accuracy failure",
		category:         "GPU",
		severity:         "high",
		rootCause:        "GPU ALU error",
	},
	"nvssvt_l1l3": {
		failureReasons:   []string{"L1/L3 cache performance test failed"},
		normalizedReason: "Cache performance degradation",
		category:         "MEMORY",
		severity:         "medium",
		rootCause:        "Cache subsystem issue",
	},
	"nvssvt_multichase": {
		failureReasons:   []string{"Memory latency test failed - pointer chase exceeded threshold"},
		normalizedReason: "Memory latency degradation",
		category:         "MEMORY",
		severity:         "medium",
		rootCause:        "Memory controller issue",
	},
	"single_node_nccl": {
		failureReasons:   []string{"Single node NCCL loopback test failed", "NVLink ring test timeout"},
		normalizedReason: "Intra-node NCCL failure",
		category:         "NETWORK",
		severity:         "high",
		rootCause:        "NVLink/NVSwitch intra-node connectivity issue",
		steps:            []string{"init", "allreduce", "broadcast", "cleanup"},
	},
	"single_node_nccl_loopback": {
		failureReasons:   []string{"NCCL loopback test failed - asymmetric bandwidth detected"},
		normalizedReason: "NCCL loopback failure",
		category:         "NETWORK",
		severity:         "high",
		rootCause:        "NVLink loopback path degradation",
	},
	"multinccl": {
		failureReasons:   []string{"Multi-node NCCL AllReduce timeout", "Cross-rack NCCL bandwidth below threshold"},
		normalizedReason: "Multi-node NCCL collective failure",
		category:         "NETWORK",
		severity:         "critical",
		rootCause:        "Network fabric or NVSwitch issue across racks",
		steps:            []string{"init", "allreduce", "allgather", "reduce_scatter"},
	},
	"multiperf": {
		failureReasons:   []string{"Multi-node performance below expected TFLOPS", "Cross-node bandwidth asymmetry detected"},
		normalizedReason: "Multi-node performance degradation",
		category:         "NETWORK",
		severity:         "high",
		rootCause:        "Network topology or congestion issue",
	},
	"unknown": {
		failureReasons:   []string{"Unknown test failed"},
		normalizedReason: "Unknown test failure",
		category:         "UNKNOWN",
		severity:         "medium",
		rootCause:        "Requires further investigation",
	},
}

// getFailureReason returns a realistic failure message for the given test type.
func getFailureReason(testName string, idx int) string {
	if data, ok := syntheticFailureDataRegistry[testName]; ok {
		return data.failureReasons[idx%len(data.failureReasons)]
	}
	return fmt.Sprintf("Test %s failed at step %d", testName, idx)
}

// getTestStep returns a test step name for multi-step tests, or nil for single-step tests.
func getTestStep(testName string, idx int) *string {
	if data, ok := syntheticFailureDataRegistry[testName]; ok && len(data.steps) > 0 {
		step := data.steps[idx%len(data.steps)]
		return &step
	}
	return nil
}

// getNormalizedReason returns a standardized failure category for the given test type.
func getNormalizedReason(testName string) string {
	if data, ok := syntheticFailureDataRegistry[testName]; ok {
		return data.normalizedReason
	}
	return "Test execution failure"
}

// categorizeFailure returns the failure category and severity for the given test type.
func categorizeFailure(testName string) (category string, severity string) {
	if data, ok := syntheticFailureDataRegistry[testName]; ok {
		return data.category, data.severity
	}
	return "UNKNOWN", "medium"
}

// getLikelyRootCause returns a probable root cause description for the given test type.
func getLikelyRootCause(testName string) string {
	if data, ok := syntheticFailureDataRegistry[testName]; ok {
		return data.rootCause
	}
	return "Requires further investigation"
}

// fakeHistoryEvent represents a single screentest_history row for seeding.
type fakeHistoryEvent struct {
	occurredAt      time.Time
	orchestrationID int64
	phaseNumber     *int
	phaseName       *string
	groupID         *string
	hostname        *string
	entityType      string
	testKind        string
	eventType       string
	workflowID      string
	runID           string
}

// insertSeedHistoryEvent inserts a single screentest_history row. Like the
// production write path, it resolves the hostname to its current registry
// datacenter_node_id; the column stays NULL when the event has no hostname or
// the node registry is not seeded (queries that match strictly by
// datacenter_node_id, like the domains summary, skip such rows).
func insertSeedHistoryEvent(ctx context.Context, tx pgx.Tx, event fakeHistoryEvent) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := tx.Exec(ctx, `
		INSERT INTO screentest_history (
			occurred_at, orchestration_id, phase_number, phase_name, group_id,
			hostname, datacenter_node_id, entity_type, test_kind, event_type,
			workflow_id, run_id, tags, tenant_uuid
		) VALUES (@occurred_at, @orchestration_id, @phase_number, @phase_name, @group_id,
			@hostname::text,
			(SELECT dn.datacenter_node_id FROM datacenter_nodes dn
			 WHERE dn.tenant_uuid = @tenant_uuid
			   AND dn.hostname = @hostname::text
			   AND dn.sync_status = 'current'
			 ORDER BY dn.version DESC LIMIT 1),
			@entity_type, @test_kind, @event_type,
			@workflow_id, @run_id, '{}'::jsonb, @tenant_uuid)
	`, pgx.NamedArgs{
		"occurred_at":      event.occurredAt,
		"orchestration_id": event.orchestrationID,
		"phase_number":     event.phaseNumber,
		"phase_name":       event.phaseName,
		"group_id":         event.groupID,
		"hostname":         event.hostname,
		"entity_type":      event.entityType,
		"test_kind":        event.testKind,
		"event_type":       event.eventType,
		"workflow_id":      event.workflowID,
		"run_id":           event.runID,
		"tenant_uuid":      tenantUUID,
	})
	return err
}
