// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results/parser"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// truncateClassificationTables resets every table the store tests write to,
// matching the convention in results/activities_test.go so subtests can share
// a pool without state leaking across them.
func truncateClassificationTables(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `TRUNCATE screentest_failure_classifications, screentest_test_failures, screentest_run_results, screentest_run_summaries, screentest_runs, screentest_history RESTART IDENTITY CASCADE`); err != nil {
		t.Fatalf("truncate: %v", err)
	}
}

// seedFailuresWithStates inserts a fresh run + summary + result + N failures.
// For each state in states: an empty string seeds an unclassified failure (no
// row in screentest_failure_classifications), any other value seeds a failure
// plus a classification row in that state. Returns (summaryID, orderedFailureIDs).
func seedFailuresWithStates(t *testing.T, ctx context.Context, pool *pgxpool.Pool, states []string) (int64, []int64) {
	t.Helper()
	runID := fmt.Sprintf("run-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}

	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}

	ids := make([]int64, 0, len(states))
	for i, state := range states {
		var failureID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_test_failures
			  (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @result_id, @test_name, @error_message)
			RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid":   tenant.DefaultTenantUUID,
				"result_id":     resultID,
				"test_name":     fmt.Sprintf("test-%d", i),
				"error_message": fmt.Sprintf("error %d", i),
			}).Scan(&failureID); err != nil {
			t.Fatalf("seed failure %d: %v", i, err)
		}
		ids = append(ids, failureID)
		if state == "" {
			continue
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
			VALUES (@tenant_uuid, @id, @state, @source)`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"id":          failureID,
				"state":       state,
				"source":      sourceForState(state),
			}); err != nil {
			t.Fatalf("seed classification %d: %v", i, err)
		}
	}
	return summaryID, ids
}

// seedFailureWithNode is the input shape for seedFailuresWithStatesAndNodes.
// state empty means seed an unclassified failure (no screentest_failure_classifications row); other
// values seed a classification row in that state. testStep is optional;
// hostname empty means skip the screentest_run_results_nodes seed (the
// failure is then "host-less" — used for the empty-hostname test case).
// confidence non-nil writes the classification row's confidence column;
// nil leaves it NULL — used to exercise the *float64 read-path NULL
// handling for ClassifiedFailure.Confidence.
// passedHostname, when non-empty, additionally registers this hostname
// in screentest_runs_nodes only (not screentest_run_results_nodes) so
// the run participates the host but the host has no failure under this
// summary — used to exercise the topology TotalHostnames > len(FailedHostnames)
// divergence.
// peerHosts attaches additional screentest_run_results_nodes rows to the
// shared failed result_id, used to model MRST/v2 multi-host results where
// peers have non-FAILED status. Empty hostStatus inserts NULL (v1 shape).
type seedFailureWithNode struct {
	state          string
	testName       string
	testStep       string
	errMsg         string
	hostname       string
	confidence     *float64
	passedHostname string
	peerHosts      []peerHost
}

type peerHost struct {
	hostname   string
	hostStatus string
}

// seedFailuresWithStatesAndNodes seeds run + summary + result + N failures with
// optional classification rows AND a per-failure host row in
// screentest_run_results_nodes (when hostname != ""). Host names are folded on
// the way in as the writer folds them, so a caller may pass either spelling and
// the fixture still stores what production stores. Returns the summary id and
// the ordered failure ids. Used by GetFailureDetails / GetSimilarPastFailures /
// GetNodeFailureHistory tests where hostname linkage is part of the read shape.
func seedFailuresWithStatesAndNodes(t *testing.T, ctx context.Context, pool *pgxpool.Pool, items []seedFailureWithNode) (int64, []int64) {
	t.Helper()
	runID := fmt.Sprintf("run-an-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}

	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}

	ids := make([]int64, 0, len(items))
	seenRunHosts := map[string]struct{}{}
	for i, it := range items {
		var failureID int64
		args := pgx.NamedArgs{
			"tenant_uuid":   tenant.DefaultTenantUUID,
			"result_id":     resultID,
			"test_name":     it.testName,
			"error_message": it.errMsg,
		}
		if it.testStep != "" {
			args["test_step"] = it.testStep
			if err := pool.QueryRow(ctx, `
				INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, test_step, error_message)
				VALUES (@tenant_uuid, @result_id, @test_name, @test_step, @error_message)
				RETURNING id`, args).Scan(&failureID); err != nil {
				t.Fatalf("seed failure %d: %v", i, err)
			}
		} else {
			if err := pool.QueryRow(ctx, `
				INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
				VALUES (@tenant_uuid, @result_id, @test_name, @error_message)
				RETURNING id`, args).Scan(&failureID); err != nil {
				t.Fatalf("seed failure %d: %v", i, err)
			}
		}
		ids = append(ids, failureID)
		if it.hostname != "" {
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
				VALUES (@tenant_uuid, @result_id, @hostname, @status)`,
				pgx.NamedArgs{
					"tenant_uuid": tenant.DefaultTenantUUID,
					"result_id":   resultID,
					"hostname":    parser.ShortHostname(it.hostname),
					"status":      results.StatusFailed,
				}); err != nil {
				t.Fatalf("seed node %d: %v", i, err)
			}
			// Mirror the hostname into screentest_runs_nodes (per-run
			// participation). PK is (run_id, hostname); dedupe in Go since
			// repeated hostnames across items are common in the test data.
			if _, dup := seenRunHosts[it.hostname]; !dup {
				if _, err := pool.Exec(ctx, `
					INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname)
					VALUES (@tenant_uuid, @run_id, @hostname)`,
					pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "hostname": it.hostname}); err != nil {
					t.Fatalf("seed run node %d: %v", i, err)
				}
				seedGroupHistoryNode(t, ctx, pool, runID, it.hostname)
				seenRunHosts[it.hostname] = struct{}{}
			}
		}
		if it.passedHostname != "" {
			if _, dup := seenRunHosts[it.passedHostname]; !dup {
				if _, err := pool.Exec(ctx, `
					INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname)
					VALUES (@tenant_uuid, @run_id, @hostname)`,
					pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "hostname": it.passedHostname}); err != nil {
					t.Fatalf("seed passed run node %d: %v", i, err)
				}
				seedGroupHistoryNode(t, ctx, pool, runID, it.passedHostname)
				seenRunHosts[it.passedHostname] = struct{}{}
			}
		}
		for j, peer := range it.peerHosts {
			peerArgs := pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"result_id":   resultID,
				"hostname":    parser.ShortHostname(peer.hostname),
			}
			if peer.hostStatus == "" {
				if _, err := pool.Exec(ctx, `
					INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
					VALUES (@tenant_uuid, @result_id, @hostname, NULL)`, peerArgs); err != nil {
					t.Fatalf("seed peer node %d/%d: %v", i, j, err)
				}
			} else {
				peerArgs["status"] = peer.hostStatus
				if _, err := pool.Exec(ctx, `
					INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
					VALUES (@tenant_uuid, @result_id, @hostname, @status)`, peerArgs); err != nil {
					t.Fatalf("seed peer node %d/%d: %v", i, j, err)
				}
			}
			if _, dup := seenRunHosts[peer.hostname]; !dup {
				if _, err := pool.Exec(ctx, `
					INSERT INTO screentest_runs_nodes (tenant_uuid, run_id, hostname)
					VALUES (@tenant_uuid, @run_id, @hostname)`,
					pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "hostname": peer.hostname}); err != nil {
					t.Fatalf("seed peer run node %d/%d: %v", i, j, err)
				}
				seedGroupHistoryNode(t, ctx, pool, runID, peer.hostname)
				seenRunHosts[peer.hostname] = struct{}{}
			}
		}
		if it.state == "" {
			continue
		}
		if it.confidence != nil {
			if _, err := pool.Exec(ctx, `
				INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source, confidence)
				VALUES (@tenant_uuid, @id, @state, @source, @confidence)`,
				pgx.NamedArgs{
					"tenant_uuid": tenant.DefaultTenantUUID,
					"id":          failureID,
					"state":       it.state,
					"source":      sourceForState(it.state),
					"confidence":  *it.confidence,
				}); err != nil {
				t.Fatalf("seed classification with confidence %d: %v", i, err)
			}
			continue
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
			VALUES (@tenant_uuid, @id, @state, @source)`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"id":          failureID,
				"state":       it.state,
				"source":      sourceForState(it.state),
			}); err != nil {
			t.Fatalf("seed classification %d: %v", i, err)
		}
	}
	return summaryID, ids
}

// sourceForState returns the classifier_source value that pairs with a given
// classification state. regex_unmatched leaves source NULL (regex disclaimed,
// agent has not yet claimed); agent_running has source NULL until the agent
// successfully terminates.
func sourceForState(state string) any {
	switch state {
	case results.ClassificationStateRegexMatched:
		return results.ClassifierSourceRegex
	case results.ClassificationStateAgentClassified,
		results.ClassificationStateAgentErrored,
		results.ClassificationStateAgentCapped:
		return results.ClassifierSourceAgent
	default:
		return nil
	}
}

// fetchClassification returns the classification row for failureID, or nil if
// the failure is pending (no row in the screentest_failure_classifications).
func fetchClassification(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failureID int64) *results.FailureClassification {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT failure_id, state, source, confidence, description,
		       shadow_agent_category, shadow_agent_confidence, shadow_agent_reasoning,
		       created_at, updated_at
		FROM screentest_failure_classifications
		WHERE failure_id = @id`, pgx.NamedArgs{"id": failureID})
	if err != nil {
		t.Fatalf("query classification %d: %v", failureID, err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[results.FailureClassification])
	if err != nil {
		t.Fatalf("scan classification %d: %v", failureID, err)
	}
	if len(got) == 0 {
		return nil
	}
	return got[0]
}

// fetchClaimerRunID returns claimer_run_id (nil for NULL). Separate
// from fetchClassification because the column is operational lock
// metadata, kept outside the read-model.
func fetchClaimerRunID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failureID int64) *string {
	t.Helper()
	var runID *string
	err := pool.QueryRow(ctx, `
		SELECT claimer_run_id
		FROM screentest_failure_classifications
		WHERE failure_id = @id`, pgx.NamedArgs{"id": failureID}).Scan(&runID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		t.Fatalf("fetch claimer_run_id for failure %d: %v", failureID, err)
	}
	return runID
}

// fetchRecoveredAt returns recovered_at (nil for NULL). Non-nil
// identifies rows that went through orphan recovery at least once.
// Separation rationale: same as fetchClaimerRunID.
func fetchRecoveredAt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failureID int64) *time.Time {
	t.Helper()
	var recoveredAt *time.Time
	err := pool.QueryRow(ctx, `
		SELECT recovered_at
		FROM screentest_failure_classifications
		WHERE failure_id = @id`, pgx.NamedArgs{"id": failureID}).Scan(&recoveredAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		t.Fatalf("fetch recovered_at for failure %d: %v", failureID, err)
	}
	return recoveredAt
}

// fetchFailureCategory pulls the failure's category fields from the parent
// table; classification ownership lives in the screentest_failure_classifications now, so the parent
// only carries the category/severity/reason that the regex rule decided.
func fetchFailureCategory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failureID int64) (category, severity, reason, rootCause *string) {
	t.Helper()
	if err := pool.QueryRow(ctx, `
		SELECT failure_category, failure_severity, normalized_reason, likely_root_cause
		FROM screentest_test_failures WHERE id = @id`,
		pgx.NamedArgs{"id": failureID}).Scan(&category, &severity, &reason, &rootCause); err != nil {
		t.Fatalf("fetch failure %d: %v", failureID, err)
	}
	return
}

func TestFailureClassificationStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	t.Run("WriteRegexClassification inserts row + writes failure category on unclassified failure", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		err := store.WriteRegexClassification(t.Context(), WriteRegexClassificationArgs{
			FailureID:        ids[0],
			Category:         "gpu",
			Severity:         "high",
			NormalizedReason: "GPU thermal",
			LikelyRootCause:  "cooling issue",
			Confidence:       0.80,
		})
		if err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}

		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil {
			t.Fatalf("classification row not inserted")
		}
		if got.State != results.ClassificationStateRegexMatched {
			t.Errorf("state: got %q, want %q", got.State, results.ClassificationStateRegexMatched)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceRegex {
			t.Errorf("source: got %v, want %q", got.Source, results.ClassifierSourceRegex)
		}
		if got.Confidence == nil || *got.Confidence != 0.80 {
			t.Errorf("confidence: got %v, want 0.80", got.Confidence)
		}

		category, severity, reason, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category == nil || *category != "GPU" {
			t.Errorf("failure_category: got %v, want %q", category, "GPU")
		}
		if severity == nil || *severity != "high" {
			t.Errorf("failure_severity: got %v, want %q", severity, "high")
		}
		if reason == nil || *reason != "GPU thermal" {
			t.Errorf("normalized_reason: got %v, want %q", reason, "GPU thermal")
		}
	})

	t.Run("WriteRegexClassification does not overwrite an already-classified row (immutability via UNIQUE)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		if err := store.WriteRegexClassification(t.Context(), WriteRegexClassificationArgs{
			FailureID: ids[0], Category: "gpu", Severity: "high",
			NormalizedReason: "first", LikelyRootCause: "first", Confidence: 0.80,
		}); err != nil {
			t.Fatalf("first WriteRegexClassification: %v", err)
		}
		if err := store.WriteRegexClassification(t.Context(), WriteRegexClassificationArgs{
			FailureID: ids[0], Category: "gpu", Severity: "high",
			NormalizedReason: "first", LikelyRootCause: "first", Confidence: 0.80,
		}); err != nil {
			t.Fatalf("second WriteRegexClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateRegexMatched {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateRegexMatched)
		}
	})

	t.Run("WriteRegexClassification cannot steal a row already claimed by agent", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentClassified})
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_test_failures
			   SET failure_category = 'NETWORK', failure_severity = 'high', normalized_reason = 'agent-pick'
			 WHERE id = @id`, pgx.NamedArgs{"id": ids[0]}); err != nil {
			t.Fatalf("pre-seed agent's parent category: %v", err)
		}
		if err := store.WriteRegexClassification(t.Context(), WriteRegexClassificationArgs{
			FailureID: ids[0], Category: "gpu", Severity: "low",
			NormalizedReason: "regex-attempt", LikelyRootCause: "regex-attempt", Confidence: 0.80,
		}); err != nil {
			t.Fatalf("WriteRegexClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentClassified {
			t.Errorf("state: got %v, want unchanged %q", got, results.ClassificationStateAgentClassified)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceAgent {
			t.Errorf("source: got %v, want unchanged %q", got.Source, results.ClassifierSourceAgent)
		}
		category, severity, reason, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category == nil || *category != "NETWORK" {
			t.Errorf("failure_category stomped by regex retry: got %v, want unchanged %q", category, "NETWORK")
		}
		if severity == nil || *severity != "high" {
			t.Errorf("failure_severity stomped by regex retry: got %v, want unchanged %q", severity, "high")
		}
		if reason == nil || *reason != "agent-pick" {
			t.Errorf("normalized_reason stomped by regex retry: got %v, want unchanged %q", reason, "agent-pick")
		}
	})

	t.Run("WriteRegexClassification on unknown failure id surfaces the FK violation", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		err := store.WriteRegexClassification(t.Context(), WriteRegexClassificationArgs{
			FailureID: 999999, Category: "gpu", Severity: "high",
			NormalizedReason: "x", LikelyRootCause: "x", Confidence: 0.80,
		})
		if err == nil {
			t.Errorf("WriteRegexClassification on unknown id: got nil error, want FK violation")
		}
	})

	t.Run("MarkRegexUnmatched inserts a regex_unmatched row with NULL source", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		if err := store.MarkRegexUnmatched(t.Context(), ids[0]); err != nil {
			t.Fatalf("MarkRegexUnmatched: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil {
			t.Fatalf("classification row not inserted")
		}
		if got.State != results.ClassificationStateRegexUnmatched {
			t.Errorf("state: got %q, want %q", got.State, results.ClassificationStateRegexUnmatched)
		}
		if got.Source != nil {
			t.Errorf("source: got %v, want nil (agent writer claims later)", got.Source)
		}
	})

	t.Run("MarkRegexUnmatched does not overwrite a row already in another state", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexMatched})
		if err := store.MarkRegexUnmatched(t.Context(), ids[0]); err != nil {
			t.Fatalf("MarkRegexUnmatched: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateRegexMatched {
			t.Errorf("state: got %v, want unchanged %q", got, results.ClassificationStateRegexMatched)
		}
	})

	t.Run("GetFailuresWithoutClassifications returns only failures with no classification row", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, failureIDs := seedFailuresWithStates(t, t.Context(), pool, []string{
			"", // unclassified
			results.ClassificationStateRegexMatched,
			results.ClassificationStateRegexUnmatched,
		})
		got, err := store.GetFailuresWithoutClassifications(t.Context(), summaryID)
		if err != nil {
			t.Fatalf("GetFailuresWithoutClassifications: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("got %d failures, want 1", len(got))
		}
		if got[0].ID != failureIDs[0] {
			t.Errorf("got failure id %d, want %d", got[0].ID, failureIDs[0])
		}
	})

	t.Run("GetFailuresWithoutClassifications returns empty slice when every failure already has a classification", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, _ := seedFailuresWithStates(t, t.Context(), pool, []string{
			results.ClassificationStateRegexMatched,
		})
		got, err := store.GetFailuresWithoutClassifications(t.Context(), summaryID)
		if err != nil {
			t.Fatalf("GetFailuresWithoutClassifications: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d failures, want 0", len(got))
		}
	})

	t.Run("GetFailuresWithoutClassifications returns empty slice for unknown summary", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := store.GetFailuresWithoutClassifications(t.Context(), 999999)
		if err != nil {
			t.Fatalf("GetFailuresWithoutClassifications: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d failures, want 0", len(got))
		}
	})

	t.Run("GetFailuresWithoutClassifications orders by failure id ascending for replay determinism", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStates(t, t.Context(), pool, []string{"", "", ""})
		got, err := store.GetFailuresWithoutClassifications(t.Context(), summaryID)
		if err != nil {
			t.Fatalf("GetFailuresWithoutClassifications: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("got %d failures, want 3", len(got))
		}
		for i, failure := range got {
			if failure.ID != ids[i] {
				t.Errorf("position %d: got id %d, want %d", i, failure.ID, ids[i])
			}
		}
	})

	t.Run("GetFailuresByState returns only rows whose classification matches", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, failureIDs := seedFailuresWithStates(t, t.Context(), pool, []string{
			"", // pending — should not appear
			results.ClassificationStateRegexUnmatched,
			results.ClassificationStateRegexMatched,
			results.ClassificationStateRegexUnmatched,
		})
		got, err := store.GetFailuresByState(t.Context(), summaryID, results.ClassificationStateRegexUnmatched)
		if err != nil {
			t.Fatalf("GetFailuresByState: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d regex_unmatched failures, want 2", len(got))
		}
		wantIDs := []int64{failureIDs[1], failureIDs[3]}
		for i, failure := range got {
			if failure.ID != wantIDs[i] {
				t.Errorf("position %d: got id %d, want %d", i, failure.ID, wantIDs[i])
			}
		}
	})

	t.Run("GetFailuresByState returns empty slice for state with no matching rows", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, _ := seedFailuresWithStates(t, t.Context(), pool, []string{
			results.ClassificationStateRegexMatched,
		})
		got, err := store.GetFailuresByState(t.Context(), summaryID, results.ClassificationStateRegexUnmatched)
		if err != nil {
			t.Fatalf("GetFailuresByState: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("got %d failures, want 0", len(got))
		}
	})

	t.Run("GetFailuresByState unknown state returns non-retryable InvalidArgument error", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := store.GetFailuresByState(t.Context(), 1, "regex_match")
		if err == nil {
			t.Fatalf("GetFailuresByState with bogus state: got nil error, want InvalidArgument")
		}
		if got != nil {
			t.Errorf("GetFailuresByState with bogus state: got %d rows, want nil", len(got))
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
		}
		if !appErr.NonRetryable() {
			t.Errorf("expected NonRetryable, got retryable error: %v", appErr)
		}
		if appErr.Type() != "InvalidArgument" {
			t.Errorf("error type: got %q, want %q", appErr.Type(), "InvalidArgument")
		}
		if !strings.Contains(appErr.Error(), "regex_match") {
			t.Errorf("error message must echo offending input; got %q", appErr.Error())
		}
	})

	t.Run("(state, source) coupling CHECK rejects internally inconsistent rows", func(t *testing.T) {
		// Direct INSERT bypasses the Store so the DB-layer constraint is what's
		// being tested, not the application-side discipline.
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		cases := []struct {
			name   string
			state  string
			source any
		}{
			{"regex_matched_with_agent_source", results.ClassificationStateRegexMatched, results.ClassifierSourceAgent},
			{"regex_unmatched_with_regex_source", results.ClassificationStateRegexUnmatched, results.ClassifierSourceRegex},
			{"regex_unmatched_with_agent_source", results.ClassificationStateRegexUnmatched, results.ClassifierSourceAgent},
			{"agent_classified_with_regex_source", results.ClassificationStateAgentClassified, results.ClassifierSourceRegex},
			{"agent_running_with_regex_source", results.ClassificationStateAgentRunning, results.ClassifierSourceRegex},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := pool.Exec(t.Context(), `
					INSERT INTO screentest_failure_classifications (tenant_uuid, failure_id, state, source)
					VALUES (@tenant_uuid, @id, @state, @source)
					ON CONFLICT (tenant_uuid, failure_id) DO UPDATE SET state = EXCLUDED.state, source = EXCLUDED.source`,
					pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": ids[0], "state": tc.state, "source": tc.source})
				if err == nil {
					t.Errorf("expected CHECK violation for (state=%q, source=%v), got nil", tc.state, tc.source)
				}
			})
		}
	})

	t.Run("ON DELETE CASCADE removes the classification when the failure is deleted", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexMatched})
		// Sanity: classification exists before delete.
		if got := fetchClassification(t, t.Context(), pool, ids[0]); got == nil {
			t.Fatalf("seed failed — classification row missing")
		}
		if _, err := pool.Exec(t.Context(),
			`DELETE FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}); err != nil {
			t.Fatalf("delete failure: %v", err)
		}
		if got := fetchClassification(t, t.Context(), pool, ids[0]); got != nil {
			t.Errorf("classification row survived parent delete: %+v (FK ON DELETE CASCADE not firing)", got)
		}
	})

	t.Run("BEFORE UPDATE trigger does NOT fire on confidence-only update", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexMatched})
		// Pre-seed updated_at to a known past value. A confidence-only UPDATE
		// must leave it untouched — the trigger's BEFORE UPDATE OF state
		// targeting and the WHEN clause both gate the bump.
		// Truncate to microsecond precision: Postgres TIMESTAMPTZ resolution
		// is 1 µs, so a Go nanosecond value won't round-trip exactly.
		past := time.Now().UTC().Add(-1 * time.Hour).Truncate(time.Microsecond)
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_failure_classifications SET updated_at = @ts WHERE failure_id = @id`,
			pgx.NamedArgs{"ts": past, "id": ids[0]}); err != nil {
			t.Fatalf("pre-seed updated_at: %v", err)
		}
		newConfidence := 0.95
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_failure_classifications SET confidence = @c WHERE failure_id = @id`,
			pgx.NamedArgs{"c": newConfidence, "id": ids[0]}); err != nil {
			t.Fatalf("update confidence: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil {
			t.Fatal("classification row missing after confidence update")
		}
		if !got.UpdatedAt.Equal(past) {
			t.Errorf("updated_at moved on non-state update: got %v, want unchanged %v", got.UpdatedAt, past)
		}
	})

	t.Run("BEFORE UPDATE trigger advances updated_at on state change", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexUnmatched})
		// Pre-seed updated_at so the test doesn't depend on transaction-clock
		// progression between two near-in-time calls.
		past := time.Now().UTC().Add(-1 * time.Hour).Truncate(time.Microsecond)
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_failure_classifications SET updated_at = @ts WHERE failure_id = @id`,
			pgx.NamedArgs{"ts": past, "id": ids[0]}); err != nil {
			t.Fatalf("pre-seed updated_at: %v", err)
		}
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_failure_classifications
			   SET state = @new_state, source = @source
			 WHERE failure_id = @id AND state = @old_state`,
			pgx.NamedArgs{
				"id":        ids[0],
				"new_state": results.ClassificationStateAgentClassified,
				"source":    results.ClassifierSourceAgent,
				"old_state": results.ClassificationStateRegexUnmatched,
			}); err != nil {
			t.Fatalf("agent state advance: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil {
			t.Fatal("classification row missing after state advance")
		}
		if !got.UpdatedAt.After(past.Add(time.Minute)) {
			t.Errorf("updated_at not bumped on state change: got %v, want > %v", got.UpdatedAt, past.Add(time.Minute))
		}
		if got.State != results.ClassificationStateAgentClassified {
			t.Errorf("state: got %q, want %q", got.State, results.ClassificationStateAgentClassified)
		}
	})
}

func TestGetFailureDetails(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	t.Run("returns full row for existing failure", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nvssvt_memtest", testStep: "dgemm", errMsg: "GPU memory error", hostname: "node-1"},
		})
		got, err := store.GetFailureDetails(t.Context(), ids[0])
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got == nil {
			t.Fatal("expected non-nil result")
		}
		if got.ErrorMessage != "GPU memory error" {
			t.Errorf("ErrorMessage: got %q, want %q", got.ErrorMessage, "GPU memory error")
		}
		if got.TestName != "nvssvt_memtest" {
			t.Errorf("TestName: got %q, want %q", got.TestName, "nvssvt_memtest")
		}
		if got.TestStep == nil || *got.TestStep != "dgemm" {
			t.Errorf("TestStep: got %v, want \"dgemm\"", got.TestStep)
		}
		if got.Hostname != "node-1" {
			t.Errorf("Hostname: got %q, want %q", got.Hostname, "node-1")
		}
		if got.SummaryID != summaryID {
			t.Errorf("SummaryID: got %d, want %d", got.SummaryID, summaryID)
		}
	})

	t.Run("returns nil for missing failureID", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := store.GetFailureDetails(t.Context(), 99999)
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got != nil {
			t.Errorf("expected nil for missing id, got %+v", got)
		}
	})

	t.Run("hostname empty when no node row exists", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nvssvt_no_node", errMsg: "boom", hostname: ""},
		})
		got, err := store.GetFailureDetails(t.Context(), ids[0])
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got.Hostname != "" {
			t.Errorf("Hostname: got %q, want empty (no node row seeded)", got.Hostname)
		}
	})

	t.Run("test_step nil when not set", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "no_step_test", errMsg: "boom", hostname: "node-1"},
		})
		got, err := store.GetFailureDetails(t.Context(), ids[0])
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got.TestStep != nil {
			t.Errorf("TestStep: got %v, want nil (test_step not seeded)", got.TestStep)
		}
	})

	t.Run("multi-host failure picks lexicographic MIN hostname", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		// Seed one failure linked to multiple hosts. We can't use
		// seedFailuresWithStatesAndNodes because it pairs one host per failure.
		// Re-use the result_id by inserting two extra screentest_run_results_nodes
		// rows.
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "mnst_t1", errMsg: "boom", hostname: "node-z"},
		})
		// Look up the result_id of the seeded failure, then add a lexicographically-
		// smaller hostname row so MIN(node-a) wins over MIN(node-z).
		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("look up result_id: %v", err)
		}
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
			 VALUES (@tenant_uuid, @result_id, 'node-a', @status)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": resultID, "status": results.StatusFailed}); err != nil {
			t.Fatalf("seed second host: %v", err)
		}
		got, err := store.GetFailureDetails(t.Context(), ids[0])
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got.Hostname != "node-a" {
			t.Errorf("Hostname: got %q, want %q (lexicographic MIN of node-a, node-z)", got.Hostname, "node-a")
		}
	})

	t.Run("representative hostname picks from FAILED peer, not alphabetically-first PASSED peer", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{
				state: "", testName: "mrst_t1", errMsg: "boom", hostname: "node-z",
				peerHosts: []peerHost{
					{hostname: "node-a", hostStatus: results.StatusPassed},
				},
			},
		})
		got, err := store.GetFailureDetails(t.Context(), ids[0])
		if err != nil {
			t.Fatalf("GetFailureDetails: %v", err)
		}
		if got.Hostname != "node-z" {
			t.Errorf("representative hostname leaked PASSED peer: got %q, want %q (FAILED host)", got.Hostname, "node-z")
		}
	})
}

// seedFailuresWithCorrections seeds run + summary + result + N failures with
// the given testName and INSERTs a screentest_classification_corrections row
// for each, applying the corresponding category. Returns the ordered failure
// ids. Each seed staggers corrected_at by i*time.Second so it orders strictly.
func seedFailuresWithCorrections(t *testing.T, ctx context.Context, pool *pgxpool.Pool, testName string, n int, categories []string) []int64 {
	t.Helper()
	if len(categories) != n {
		t.Fatalf("seedFailuresWithCorrections: len(categories)=%d, want %d", len(categories), n)
	}
	runID := fmt.Sprintf("run-cor-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	ids := make([]int64, 0, n)
	for i := 0; i < n; i++ {
		var failureID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @rid, @name, @msg) RETURNING id`,
			pgx.NamedArgs{
				"tenant_uuid": tenant.DefaultTenantUUID,
				"rid":         resultID,
				"name":        testName,
				"msg":         fmt.Sprintf("error message body %d", i),
			}).Scan(&failureID); err != nil {
			t.Fatalf("seed failure %d: %v", i, err)
		}
		ids = append(ids, failureID)
		correctedAt := time.Now().Add(time.Duration(i) * time.Second)
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_classification_corrections
			  (tenant_uuid, failure_id, operator_category, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @id, @cat, 'op-test', @at)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID, "cat": categories[i], "at": correctedAt}); err != nil {
			t.Fatalf("seed correction %d: %v", i, err)
		}
	}
	return ids
}

// seedFailuresWithCorrectionsOldAt seeds a single failure with the given
// testName and a correction row whose corrected_at timestamp is fixed to the
// caller-provided value. Used to test lookback-window exclusion.
func seedFailuresWithCorrectionsOldAt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, testName string, correctedAt time.Time, category string) int64 {
	t.Helper()
	runID := fmt.Sprintf("run-cor-old-%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
		VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
		t.Fatalf("seed run: %v", err)
	}
	var summaryID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_summaries
		  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
		VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
		t.Fatalf("seed summary: %v", err)
	}
	var resultID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
		VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status)
		RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
		t.Fatalf("seed result: %v", err)
	}
	var failureID int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
		VALUES (@tenant_uuid, @rid, @name, 'old error') RETURNING id`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "rid": resultID, "name": testName}).Scan(&failureID); err != nil {
		t.Fatalf("seed failure: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_classification_corrections
		  (tenant_uuid, failure_id, operator_category, corrected_by, corrected_at)
		VALUES (@tenant_uuid, @id, @cat, 'op-test', @at)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID, "cat": category, "at": correctedAt}); err != nil {
		t.Fatalf("seed correction: %v", err)
	}
	return failureID
}

func TestGetSimilarPastFailures(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	t.Run("returns corrected classifications ordered by corrected_at DESC", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		ids := seedFailuresWithCorrections(t, t.Context(), pool, "multinccl_run", 3,
			[]string{"NETWORK", "NETWORK", "GPU"})
		got, err := store.GetSimilarPastFailures(t.Context(), "multinccl_run")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 3 {
			t.Fatalf("len: got %d, want 3", len(got))
		}
		// Sentinel pin (most recent first) + pairwise strict-DESC across all
		// rows. Catches a regression that returns the right count but in
		// arbitrary order — the seed staggers corrected_at via
		// seedFailuresWithCorrections's i*time.Second offset, so ties cannot
		// hide a wrong sort.
		if got[0].FailureID != ids[2] {
			t.Errorf("RecentFailures[0].FailureID: got %d, want %d (most recent)", got[0].FailureID, ids[2])
		}
		if got[1].FailureID != ids[1] {
			t.Errorf("RecentFailures[1].FailureID: got %d, want %d", got[1].FailureID, ids[1])
		}
		if got[2].FailureID != ids[0] {
			t.Errorf("RecentFailures[2].FailureID: got %d, want %d (least recent)", got[2].FailureID, ids[0])
		}
		if got[0].OperatorCategory != "GPU" {
			t.Errorf("first row category: got %q, want %q", got[0].OperatorCategory, "GPU")
		}
		for i := 1; i < len(got); i++ {
			if !got[i-1].CorrectedAt.After(got[i].CorrectedAt) {
				t.Errorf("got[%d].CorrectedAt %v not strictly after got[%d].CorrectedAt %v",
					i-1, got[i-1].CorrectedAt, i, got[i].CorrectedAt)
			}
		}
	})

	t.Run("error_message > 500 chars is truncated to 500 in excerpt", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		runID := fmt.Sprintf("run-long-%d", time.Now().UnixNano())
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		var summaryID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		var resultID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
			t.Fatalf("seed result: %v", err)
		}
		longMsg := strings.Repeat("a", 1500)
		var failureID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @rid, @name, @msg) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "rid": resultID, "name": "long_msg_test", "msg": longMsg}).Scan(&failureID); err != nil {
			t.Fatalf("seed long-message failure: %v", err)
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_corrections
			  (tenant_uuid, failure_id, operator_category, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @id, @cat, 'op-test', NOW())`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID, "cat": "NETWORK"}); err != nil {
			t.Fatalf("seed correction: %v", err)
		}
		got, err := store.GetSimilarPastFailures(t.Context(), "long_msg_test")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("len: got %d, want 1", len(got))
		}
		// LEFT() in PostgreSQL is character-count, not byte-count; the
		// constant similarPastFailureExcerptChars governs the cap. A
		// regression that drops LEFT() or changes the cap would fail this.
		if len(got[0].ErrorMessageExcerpt) != similarPastFailureExcerptChars {
			t.Errorf("ErrorMessageExcerpt length: got %d, want %d", len(got[0].ErrorMessageExcerpt), similarPastFailureExcerptChars)
		}
	})

	t.Run("error_message omitted on insert yields empty excerpt (migration 135 DEFAULT '')", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		runID := fmt.Sprintf("run-default-%d", time.Now().UnixNano())
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		var summaryID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		var resultID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
			t.Fatalf("seed result: %v", err)
		}
		// Per migration 135, error_message is NOT NULL DEFAULT ''. Omitting
		// the column on INSERT gives '' rather than NULL — the read returns
		// an empty excerpt. Guards against a regression that re-introduces
		// nullability or removes the DEFAULT.
		var failureID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name)
			VALUES (@tenant_uuid, @rid, @name) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "rid": resultID, "name": "default_msg_test"}).Scan(&failureID); err != nil {
			t.Fatalf("seed default-message failure: %v", err)
		}
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_corrections
			  (tenant_uuid, failure_id, operator_category, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @id, @cat, 'op-test', NOW())`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID, "cat": "NETWORK"}); err != nil {
			t.Fatalf("seed correction: %v", err)
		}
		got, err := store.GetSimilarPastFailures(t.Context(), "default_msg_test")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("len: got %d, want 1", len(got))
		}
		if got[0].ErrorMessageExcerpt != "" {
			t.Errorf("ErrorMessageExcerpt: got %q, want empty (DEFAULT '')", got[0].ErrorMessageExcerpt)
		}
	})

	t.Run("returns all matching corrections within lookback (no Go-side cap)", func(t *testing.T) {
		// Per maintainer review, GetSimilarPastFailures has no Go-side cap —
		// the 90-day lookback + test_name filter is the natural bound. Seed
		// 12 corrections in-window and assert all 12 come back.
		truncateClassificationTables(t, t.Context(), pool)
		categories := make([]string, 12)
		for i := range categories {
			categories[i] = "NETWORK"
		}
		_ = seedFailuresWithCorrections(t, t.Context(), pool, "multinccl_run", 12, categories)
		got, err := store.GetSimilarPastFailures(t.Context(), "multinccl_run")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 12 {
			t.Errorf("len: got %d, want 12 (all in-window, no cap)", len(got))
		}
	})

	t.Run("excludes corrections older than 90 days", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_ = seedFailuresWithCorrectionsOldAt(t, t.Context(), pool, "multinccl_run",
			time.Now().Add(-100*24*time.Hour), "NETWORK")
		got, err := store.GetSimilarPastFailures(t.Context(), "multinccl_run")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected lookback to exclude old corrections, got %d", len(got))
		}
	})

	t.Run("excludes rows with NULL operator_category (node advanced, not classified)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		// A correction row with a NULL operator_category (the operator advanced
		// the node without labeling the failure) must NOT enter few-shot — it is
		// the advance-only signal the clean-only filter rejects.
		runID := fmt.Sprintf("run-nullop-%d", time.Now().UnixNano())
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		var summaryID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		var resultID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'test-suite', '', @status) RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&resultID); err != nil {
			t.Fatalf("seed result: %v", err)
		}
		var failureID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @rid, @name, 'err') RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "rid": resultID, "name": "nullop_test"}).Scan(&failureID); err != nil {
			t.Fatalf("seed failure: %v", err)
		}
		// operator_category omitted -> NULL (advance-only, no label).
		if _, err := pool.Exec(t.Context(), `
			INSERT INTO screentest_classification_corrections
			  (tenant_uuid, failure_id, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @id, 'op-test', NOW())`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID}); err != nil {
			t.Fatalf("seed correction: %v", err)
		}
		got, err := store.GetSimilarPastFailures(t.Context(), "nullop_test")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("len: got %d, want 0 (NULL operator_category must be excluded)", len(got))
		}
	})

	t.Run("returns empty slice for unknown test_name (no error)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := store.GetSimilarPastFailures(t.Context(), "no_such_test")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected empty slice, got %d rows", len(got))
		}
	})

	t.Run("returns empty slice for empty test_name (no error)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		got, err := store.GetSimilarPastFailures(t.Context(), "")
		if err != nil {
			t.Fatalf("GetSimilarPastFailures: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("expected empty slice for empty test_name, got %d rows", len(got))
		}
	})
}

// truncateNodeHistory clears the node_history table between subtests.
// node_history is not in the screentest cascade chain (it's a top-level
// breakfix table), so it needs its own truncate. Used by
// TestGetNodeFailureHistory.
func truncateNodeHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(ctx, `TRUNCATE node_history RESTART IDENTITY`); err != nil {
		t.Fatalf("truncate node_history: %v", err)
	}
}

// seedNodeHistoryEvents inserts n events of eventType for hostname at
// occurredAt + i seconds (i in 0..n-1) so MAX(occurred_at) is deterministic.
// tenant_uuid is omitted; the column DEFAULT (00000000-...-0001) fills it.
func seedNodeHistoryEvents(t *testing.T, ctx context.Context, pool *pgxpool.Pool, hostname, eventType string, occurredAt time.Time, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		ts := occurredAt.Add(time.Duration(i) * time.Second)
		if _, err := pool.Exec(ctx, `
			INSERT INTO node_history (hostname, workflow_id, event_type, tags, occurred_at)
			VALUES (@hostname, @wf, @event_type, '{}'::jsonb, @at)`,
			pgx.NamedArgs{
				"hostname":   hostname,
				"wf":         fmt.Sprintf("wf-bx-%d", i),
				"event_type": eventType,
				"at":         ts,
			}); err != nil {
			t.Fatalf("seed node_history %d: %v", i, err)
		}
	}
}

func TestGetNodeFailureHistory(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	t.Run("returns counts and recent failures for hostname with both", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-A", "ENTERED_BREAKFIX",
			time.Now().Add(-3*24*time.Hour), 2)
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nccl_t1", errMsg: "boom1", hostname: "node-A"},
			{state: results.ClassificationStateRegexMatched, testName: "nccl_t2", errMsg: "boom2", hostname: "node-A"},
		})
		got, err := store.GetNodeFailureHistory(t.Context(), "node-A", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 2 {
			t.Errorf("BreakfixCount: got %d, want 2", got.BreakfixCount)
		}
		if got.LastBreakfixAt == nil {
			t.Error("LastBreakfixAt: got nil, want non-nil")
		}
		if len(got.RecentFailures) != 2 {
			t.Errorf("RecentFailures: got %d, want 2", len(got.RecentFailures))
		}
	})

	// Every case above pairs a short name with a short name, so none of them can
	// observe a caller arriving under the other convention.
	t.Run("qualified hostname finds history recorded under the short name", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-F", "ENTERED_BREAKFIX",
			time.Now().Add(-3*24*time.Hour), 2)
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nccl_t1", errMsg: "boom", hostname: "node-F.example-cluster-1"},
		})

		got, err := store.GetNodeFailureHistory(t.Context(), "node-F.example-cluster-1", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 2 {
			t.Errorf("BreakfixCount: got %d, want 2; the breakfix events are recorded under the short name and must still be found", got.BreakfixCount)
		}
		if got.LastBreakfixAt == nil {
			t.Error("LastBreakfixAt: got nil, want non-nil")
		}
		// Asserted so a shared-helper refactor that widened this half too would
		// be a visible change rather than a silent one.
		if len(got.RecentFailures) != 1 {
			t.Errorf("RecentFailures: got %d, want 1", len(got.RecentFailures))
		}
	})

	t.Run("breakfix_count zero when no breakfix events", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "nccl_t1", errMsg: "boom", hostname: "node-B"},
		})
		got, err := store.GetNodeFailureHistory(t.Context(), "node-B", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 0 {
			t.Errorf("BreakfixCount: got %d, want 0", got.BreakfixCount)
		}
		if got.LastBreakfixAt != nil {
			t.Errorf("LastBreakfixAt: got %v, want nil", got.LastBreakfixAt)
		}
		if len(got.RecentFailures) != 1 {
			t.Errorf("RecentFailures: got %d, want 1", len(got.RecentFailures))
		}
	})

	t.Run("recent_failures empty when only breakfixes exist", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-C", "ENTERED_BREAKFIX",
			time.Now().Add(-2*24*time.Hour), 1)
		got, err := store.GetNodeFailureHistory(t.Context(), "node-C", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 1 {
			t.Errorf("BreakfixCount: got %d, want 1", got.BreakfixCount)
		}
		if len(got.RecentFailures) != 0 {
			t.Errorf("RecentFailures: got %d, want 0", len(got.RecentFailures))
		}
	})

	t.Run("all-zero shape when hostname has no events", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		got, err := store.GetNodeFailureHistory(t.Context(), "node-unknown", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 0 || got.LastBreakfixAt != nil || len(got.RecentFailures) != 0 {
			t.Errorf("expected all-zero shape, got %+v", got)
		}
	})

	t.Run("excludes events older than the lookback window", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		seedNodeHistoryEvents(t, t.Context(), pool, "node-D", "ENTERED_BREAKFIX",
			time.Now().Add(-100*24*time.Hour), 3)
		got, err := store.GetNodeFailureHistory(t.Context(), "node-D", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if got.BreakfixCount != 0 {
			t.Errorf("BreakfixCount: got %d, want 0 (events older than 30d should be excluded)", got.BreakfixCount)
		}
	})

	t.Run("returns all matching recent_failures within lookback (no Go-side cap)", func(t *testing.T) {
		// Per maintainer review, GetNodeFailureHistory has no Go-side cap on
		// recent_failures — the caller-supplied lookback + hostname filter is
		// the natural bound. Seed 25 failures in-window and assert all 25
		// come back.
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		items := make([]seedFailureWithNode, 25)
		for i := range items {
			items[i] = seedFailureWithNode{state: "", testName: fmt.Sprintf("test_%d", i), errMsg: "boom", hostname: "node-E"}
		}
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, items)
		got, err := store.GetNodeFailureHistory(t.Context(), "node-E", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if len(got.RecentFailures) != 25 {
			t.Errorf("RecentFailures: got %d, want 25 (all in-window, no cap)", len(got.RecentFailures))
		}
	})

	t.Run("error_message > 500 chars is truncated to 500 in excerpt", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "long_msg_node", errMsg: strings.Repeat("a", 1500), hostname: "node-LM"},
		})
		_ = ids
		got, err := store.GetNodeFailureHistory(t.Context(), "node-LM", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if len(got.RecentFailures) != 1 {
			t.Fatalf("RecentFailures: got %d, want 1", len(got.RecentFailures))
		}
		if len(got.RecentFailures[0].ErrorMessageExcerpt) != nodeFailureHistoryExcerptChars {
			t.Errorf("ErrorMessageExcerpt length: got %d, want %d",
				len(got.RecentFailures[0].ErrorMessageExcerpt), nodeFailureHistoryExcerptChars)
		}
	})

	t.Run("error_message defaults to empty when omitted on insert (migration 135 DEFAULT '')", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		// Seed via the helper for the run/summary/result/host plumbing, then
		// blank the error_message by writing '' (the post-135 DEFAULT). The
		// helper always supplies a value; the in-place UPDATE simulates the
		// "omitted on insert" path the migration 135 DEFAULT actually serves.
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "default_msg_node", errMsg: "placeholder", hostname: "node-NM"},
		})
		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_test_failures SET error_message = DEFAULT WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}); err != nil {
			t.Fatalf("reset error_message to default: %v", err)
		}
		got, err := store.GetNodeFailureHistory(t.Context(), "node-NM", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if len(got.RecentFailures) != 1 {
			t.Fatalf("RecentFailures: got %d, want 1", len(got.RecentFailures))
		}
		if got.RecentFailures[0].ErrorMessageExcerpt != "" {
			t.Errorf("ErrorMessageExcerpt: got %q, want empty (DEFAULT '')",
				got.RecentFailures[0].ErrorMessageExcerpt)
		}
	})

	t.Run("duplicate (result_id, hostname) rows do not fan out into duplicate failures", func(t *testing.T) {
		// Schema permits multiple rows with the same (result_id, hostname) in
		// screentest_run_results_nodes — there is no UNIQUE constraint on the
		// pair. A JOIN-based query would fan out the same failure into
		// multiple rows; the EXISTS semi-join guards against this.
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "mnst_dup", errMsg: "boom", hostname: "node-G"},
		})
		// Seed a duplicate (result_id, hostname) row deliberately.
		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("look up result_id: %v", err)
		}
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO screentest_run_results_nodes (tenant_uuid, result_id, hostname, host_status)
			 VALUES (@tenant_uuid, @result_id, @hostname, @status)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": resultID, "hostname": "node-G", "status": results.StatusFailed}); err != nil {
			t.Fatalf("seed duplicate node row: %v", err)
		}
		got, err := store.GetNodeFailureHistory(t.Context(), "node-G", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if len(got.RecentFailures) != 1 {
			t.Errorf("RecentFailures: got %d, want 1 (duplicate node rows must not fan out)", len(got.RecentFailures))
		}
	})

	t.Run("recent_failures order is created_at DESC", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		_, ids := seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{state: "", testName: "first", errMsg: "boom", hostname: "node-F"},
			{state: "", testName: "second", errMsg: "boom", hostname: "node-F"},
			{state: "", testName: "third", errMsg: "boom", hostname: "node-F"},
		})
		// Force distinct created_at values: NOW() can return the same timestamp
		// across rapid back-to-back INSERTs, making a strict-DESC assertion
		// pass vacuously. Stagger explicitly so a regression that swaps the
		// ORDER BY column is observable.
		for i, id := range ids {
			if _, err := pool.Exec(t.Context(),
				`UPDATE screentest_test_failures SET created_at = @ts WHERE id = @id`,
				pgx.NamedArgs{
					"ts": time.Now().Add(time.Duration(i) * time.Second),
					"id": id,
				}); err != nil {
				t.Fatalf("stagger created_at for failure %d: %v", id, err)
			}
		}
		got, err := store.GetNodeFailureHistory(t.Context(), "node-F", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory: %v", err)
		}
		if len(got.RecentFailures) != 3 {
			t.Fatalf("RecentFailures len: got %d, want 3", len(got.RecentFailures))
		}
		// Most recent first: ids[2] (offset 2s) > ids[1] (offset 1s) > ids[0] (offset 0s).
		if got.RecentFailures[0].FailureID != ids[2] {
			t.Errorf("RecentFailures[0].FailureID: got %d, want %d (most recent)", got.RecentFailures[0].FailureID, ids[2])
		}
		for i := 1; i < len(got.RecentFailures); i++ {
			if !got.RecentFailures[i-1].CreatedAt.After(got.RecentFailures[i].CreatedAt) {
				t.Errorf("RecentFailures[%d].CreatedAt %v not strictly after RecentFailures[%d].CreatedAt %v",
					i-1, got.RecentFailures[i-1].CreatedAt, i, got.RecentFailures[i].CreatedAt)
			}
		}
	})

	t.Run("PASSED peer on failed multi-host result does not see the failure", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		truncateNodeHistory(t, t.Context(), pool)
		_, _ = seedFailuresWithStatesAndNodes(t, t.Context(), pool, []seedFailureWithNode{
			{
				state: "", testName: "mrst-t1", errMsg: "boom", hostname: "node-failed",
				peerHosts: []peerHost{
					{hostname: "node-passed", hostStatus: results.StatusPassed},
				},
			},
		})
		failed, err := store.GetNodeFailureHistory(t.Context(), "node-failed", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory(node-failed): %v", err)
		}
		if len(failed.RecentFailures) != 1 {
			t.Errorf("node-failed RecentFailures: got %d, want 1", len(failed.RecentFailures))
		}
		passed, err := store.GetNodeFailureHistory(t.Context(), "node-passed", 30*24*time.Hour)
		if err != nil {
			t.Fatalf("GetNodeFailureHistory(node-passed): %v", err)
		}
		if len(passed.RecentFailures) != 0 {
			t.Errorf("node-passed RecentFailures leaked through host_status filter: got %d, want 0", len(passed.RecentFailures))
		}
	})
}

// TestFailureClassificationStore_AgentClassification covers the per-failure
// agent classification lifecycle on FailureClassificationStore: AcquireAgentLock
// (regex_unmatched -> agent_running), WriteAgentClassification (terminal-state
// transitions + parent-category propagation + NULL-confidence contract), and
// WriteAgentClassificationMetrics (retry idempotency under the partial UNIQUE
// constraint). Sister to TestFailureClassificationStore (regex side) and
// TestFailureClassificationStore_UpsertCorrections (operator-correction side).
func TestFailureClassificationStore_AgentClassification(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	const testRunIDA = "test-run-id-a"
	const testRunIDB = "test-run-id-b"

	t.Run("AcquireAgentLock advances a regex_unmatched row to agent_running and stamps the caller's RunID", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexUnmatched})
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock: %v", err)
		}
		if !claimed {
			t.Fatalf("AcquireAgentLock: got claimed=false, want true")
		}
		if recovered {
			t.Errorf("AcquireAgentLock fresh claim: got recovered=true, want false")
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentRunning {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateAgentRunning)
		}
		if got.Source != nil {
			t.Errorf("source: got %v, want nil during agent_running", got.Source)
		}
		gotRunID := fetchClaimerRunID(t, t.Context(), pool, ids[0])
		if gotRunID == nil || *gotRunID != testRunIDA {
			t.Errorf("claimer_run_id: got %v, want %q", gotRunID, testRunIDA)
		}
		// Fresh claim isn't a reclaim — recovered_at stays NULL.
		if recoveredAt := fetchRecoveredAt(t, t.Context(), pool, ids[0]); recoveredAt != nil {
			t.Errorf("recovered_at: got %v, want NULL on fresh claim", *recoveredAt)
		}
	})

	t.Run("AcquireAgentLock is idempotent under same-RunID retry (worker-crash orphan recovery)", func(t *testing.T) {
		// Worker-crash scenario: activity ACK persisted but workflow state
		// commit did not — Temporal retries within the same execution. The
		// retry must reclaim its own lock so the workflow can proceed.
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexUnmatched})
		first, firstRecovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil || !first {
			t.Fatalf("first AcquireAgentLock: claimed=%v err=%v", first, err)
		}
		if firstRecovered {
			t.Errorf("first AcquireAgentLock: got recovered=true, want false (fresh claim path)")
		}
		second, secondRecovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("second AcquireAgentLock (same RunID): %v", err)
		}
		if !second {
			t.Errorf("second AcquireAgentLock (same RunID): got claimed=false, want true (orphan recovery within same execution)")
		}
		if !secondRecovered {
			t.Errorf("second AcquireAgentLock (same RunID): got recovered=false, want true (reclaim branch)")
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentRunning {
			t.Errorf("state: got %v, want unchanged %q", got, results.ClassificationStateAgentRunning)
		}
		gotRunID := fetchClaimerRunID(t, t.Context(), pool, ids[0])
		if gotRunID == nil || *gotRunID != testRunIDA {
			t.Errorf("claimer_run_id: got %v, want unchanged %q", gotRunID, testRunIDA)
		}
		// Reclaim must stamp recovered_at — the operator-visible signal.
		if recoveredAt := fetchRecoveredAt(t, t.Context(), pool, ids[0]); recoveredAt == nil {
			t.Errorf("recovered_at: got NULL, want non-NULL after same-RunID reclaim")
		}
	})

	t.Run("AcquireAgentLock refuses to re-acquire a row locked by a different RunID (cross-run isolation)", func(t *testing.T) {
		// A second execution attempting an in-flight claim must fail
		// closed.
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexUnmatched})
		first, firstRecovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil || !first {
			t.Fatalf("first AcquireAgentLock: claimed=%v err=%v", first, err)
		}
		if firstRecovered {
			t.Errorf("first AcquireAgentLock: got recovered=true, want false (fresh claim path)")
		}
		second, secondRecovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDB)
		if err != nil {
			t.Fatalf("second AcquireAgentLock (different RunID): %v", err)
		}
		if second || secondRecovered {
			t.Errorf("second AcquireAgentLock (different RunID): got (claimed, recovered)=(%v, %v), want (false, false)", second, secondRecovered)
		}
		gotRunID := fetchClaimerRunID(t, t.Context(), pool, ids[0])
		if gotRunID == nil || *gotRunID != testRunIDA {
			t.Errorf("claimer_run_id: got %v, want unchanged %q (must not be overwritten by losing claim)", gotRunID, testRunIDA)
		}
		// A rejected hijack must not stamp recovered_at (no
		// false-positive recovery signal).
		if recoveredAt := fetchRecoveredAt(t, t.Context(), pool, ids[0]); recoveredAt != nil {
			t.Errorf("recovered_at: got %v, want NULL after rejected cross-RunID claim", *recoveredAt)
		}
	})

	t.Run("AcquireAgentLock cannot recover a legacy agent_running row with NULL claimer_run_id", func(t *testing.T) {
		// Legacy pre-migration rows carry NULL claimer_run_id and are
		// intentionally out of scope for automatic recovery.
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		// seedFailuresWithStates writes NULL claimer_run_id by default
		// (the migration column defaults to NULL; the seeder doesn't set it).
		preID := fetchClaimerRunID(t, t.Context(), pool, ids[0])
		if preID != nil {
			t.Fatalf("test precondition: expected claimer_run_id=NULL on legacy row, got %q", *preID)
		}
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock on legacy NULL row: %v", err)
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock on legacy NULL row: got (claimed, recovered)=(%v, %v), want (false, false) — NULL claimer_run_id excludes both branches", claimed, recovered)
		}
		postID := fetchClaimerRunID(t, t.Context(), pool, ids[0])
		if postID != nil {
			t.Errorf("claimer_run_id: got %q after failed claim, want unchanged NULL", *postID)
		}
	})

	t.Run("AcquireAgentLock refuses to advance a regex_matched row", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexMatched})
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock: %v", err)
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock over regex_matched: got (claimed, recovered)=(%v, %v), want (false, false)", claimed, recovered)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateRegexMatched {
			t.Errorf("state: got %v, want unchanged %q", got, results.ClassificationStateRegexMatched)
		}
	})

	t.Run("AcquireAgentLock refuses to advance a terminal agent_classified row", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentClassified})
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock: %v", err)
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock over agent_classified: got (claimed, recovered)=(%v, %v), want (false, false)", claimed, recovered)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentClassified {
			t.Errorf("state: got %v, want unchanged %q", got, results.ClassificationStateAgentClassified)
		}
	})

	t.Run("AcquireAgentLock returns false on unknown failure id without error (fails closed)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), 999999, testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock on unknown id: got error %v, want nil (precondition unmet should fail closed, not error)", err)
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock on unknown id: got (claimed, recovered)=(%v, %v), want (false, false)", claimed, recovered)
		}
	})

	t.Run("AcquireAgentLock returns an error on empty RunID (fails fast at the store boundary)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateRegexUnmatched})
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], "")
		if err == nil {
			t.Fatalf("AcquireAgentLock with empty RunID: got nil error, want validation failure")
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock with empty RunID: got (claimed, recovered)=(%v, %v), want (false, false)", claimed, recovered)
		}
	})

	t.Run("AcquireAgentLock returns false on a failure that exists but has no classification row (regex hasn't run)", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		// Seed an unclassified failure (empty state == no classification row written).
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		claimed, recovered, err := store.AcquireAgentLock(t.Context(), ids[0], testRunIDA)
		if err != nil {
			t.Fatalf("AcquireAgentLock on pending failure: got error %v, want nil", err)
		}
		if claimed || recovered {
			t.Errorf("AcquireAgentLock on pending failure: got (claimed, recovered)=(%v, %v), want (false, false) (precondition: regex must run first)", claimed, recovered)
		}
		// Verify no row was created — the agent path does not create rows from nothing.
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got != nil {
			t.Errorf("AcquireAgentLock on pending failure created a row: %v, want nil (no classification row)", got)
		}
	})

	t.Run("WriteAgentClassification writes terminal agent_classified state and parent failure_category", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		const wantDescription = "strong signal from nvlink error pattern in nccl test"
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID:   ids[0],
			State:       results.ClassificationStateAgentClassified,
			Category:    "gpu",
			Description: wantDescription,
		})
		if err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentClassified {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateAgentClassified)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceAgent {
			t.Errorf("source: got %v, want %q", got.Source, results.ClassifierSourceAgent)
		}
		if got != nil && (got.Description == nil || *got.Description != wantDescription) {
			t.Errorf("description: got %v, want %q", got.Description, wantDescription)
		}
		// Agent rows leave confidence NULL — the categorical agent does not
		// emit a probability and the runtime does not expose logprobs.
		if got != nil && got.Confidence != nil {
			t.Errorf("confidence: got %v, want nil (agent rows stay NULL)", *got.Confidence)
		}
		category, _, _, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category == nil || *category != "GPU" {
			t.Errorf("failure_category: got %v, want %q", category, "GPU")
		}
	})

	t.Run("WriteAgentClassification writes agent_errored without touching parent category", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     results.ClassificationStateAgentErrored,
		})
		if err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentErrored {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateAgentErrored)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceAgent {
			t.Errorf("source: got %v, want %q", got.Source, results.ClassifierSourceAgent)
		}
		category, _, _, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category != nil {
			t.Errorf("failure_category: got %v, want nil (no parent write on error)", *category)
		}
	})

	t.Run("WriteAgentClassification writes agent_capped without touching parent category", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     results.ClassificationStateAgentCapped,
		})
		if err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentCapped {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateAgentCapped)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceAgent {
			t.Errorf("source: got %v, want %q", got.Source, results.ClassifierSourceAgent)
		}
	})

	t.Run("WriteAgentClassification writes unclassifiable with NULL source per the coupling CHECK", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     results.ClassificationStateUnclassifiable,
		})
		if err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}
		got := fetchClassification(t, t.Context(), pool, ids[0])
		if got == nil || got.State != results.ClassificationStateUnclassifiable {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateUnclassifiable)
		}
		if got.Source != nil {
			t.Errorf("source: got %v, want nil for unclassifiable", got.Source)
		}
		category, _, _, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category != nil {
			t.Errorf("failure_category: got %v, want nil (no parent write on unclassifiable)", *category)
		}
	})

	t.Run("WriteAgentClassification no-ops on a row that is not agent_running", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentClassified})
		if _, err := pool.Exec(t.Context(), `
			UPDATE screentest_test_failures
			   SET failure_category = 'NETWORK'
			 WHERE id = @id`, pgx.NamedArgs{"id": ids[0]}); err != nil {
			t.Fatalf("pre-seed parent category: %v", err)
		}
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     results.ClassificationStateAgentClassified,
			Category:  "gpu",
		})
		if err != nil {
			t.Fatalf("WriteAgentClassification (no-op path): %v", err)
		}
		category, _, _, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category == nil || *category != "NETWORK" {
			t.Errorf("failure_category stomped on no-op path: got %v, want unchanged %q", category, "NETWORK")
		}
	})

	t.Run("WriteAgentClassification rejects invalid terminal state", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     "garbage_state",
		})
		if err == nil {
			t.Errorf("WriteAgentClassification with invalid state: got nil error, want NonRetryable InvalidArgument")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Errorf("expected *temporal.ApplicationError, got %T: %v", err, err)
		} else if appErr.Type() != "InvalidArgument" {
			t.Errorf("expected type=InvalidArgument, got %q", appErr.Type())
		}
	})

	t.Run("WriteAgentClassification rejects empty Category when state is agent_classified", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})
		err := store.WriteAgentClassification(t.Context(), WriteAgentClassificationArgs{
			FailureID: ids[0],
			State:     results.ClassificationStateAgentClassified,
			Category:  "",
		})
		if err == nil {
			t.Fatalf("agent_classified with empty Category: got nil error, want NonRetryable InvalidArgument")
		}
		var appErr *temporal.ApplicationError
		if !errors.As(err, &appErr) {
			t.Errorf("expected *temporal.ApplicationError, got %T: %v", err, err)
		} else if appErr.Type() != "InvalidArgument" {
			t.Errorf("expected type=InvalidArgument, got %q", appErr.Type())
		}
		// Verify parent failure_category was not stomped.
		category, _, _, _ := fetchFailureCategory(t, t.Context(), pool, ids[0])
		if category != nil && *category != "" {
			t.Errorf("failure_category should be untouched on validation failure, got %v", *category)
		}
	})

	t.Run("WriteAgentClassificationMetrics is idempotent — a retry does not double-insert", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})

		first := WriteAgentClassificationMetricsArgs{
			FailureID: ids[0], SummaryID: summaryID, Iterations: 3, DurationMs: 1500,
		}
		if err := store.WriteAgentClassificationMetrics(t.Context(), first); err != nil {
			t.Fatalf("first WriteAgentClassificationMetrics: %v", err)
		}
		// Simulate a Temporal activity retry with the same args.
		if err := store.WriteAgentClassificationMetrics(t.Context(), first); err != nil {
			t.Fatalf("second WriteAgentClassificationMetrics (retry): %v", err)
		}

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_metrics WHERE failure_id = @id AND step = 'agent_classification'`,
			pgx.NamedArgs{"id": ids[0]},
		).Scan(&rowCount); err != nil {
			t.Fatalf("count metrics: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("metrics row count after retry: got %d, want 1 (idempotent guard)", rowCount)
		}
	})

	t.Run("WriteRunRecommendationMetrics writes a run-level row (failure_id NULL) and is idempotent", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, _ := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentClassified})

		args := WriteAgentClassificationMetricsArgs{
			SummaryID: summaryID, Iterations: 5, DurationMs: 3300,
			TokensInput: 9000, TokensOutput: 600, ModelName: "gpt-4o", EffortLevel: "high",
			AgentLabel: "screentest-run-recommendation",
		}
		if err := store.WriteRunRecommendationMetrics(t.Context(), args); err != nil {
			t.Fatalf("first WriteRunRecommendationMetrics: %v", err)
		}
		// Temporal activity retry with the same args must not double-insert.
		if err := store.WriteRunRecommendationMetrics(t.Context(), args); err != nil {
			t.Fatalf("second WriteRunRecommendationMetrics (retry): %v", err)
		}

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_metrics WHERE summary_id = @s AND step = 'agent_recommendation'`,
			pgx.NamedArgs{"s": summaryID}).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("run-level metrics rows after retry: got %d, want 1 (partial-unique idempotent guard)", rowCount)
		}

		var (
			failureID *int64
			tokensIn  int64
		)
		if err := pool.QueryRow(t.Context(),
			`SELECT failure_id, tokens_input FROM screentest_classification_metrics WHERE summary_id = @s AND step = 'agent_recommendation'`,
			pgx.NamedArgs{"s": summaryID}).Scan(&failureID, &tokensIn); err != nil {
			t.Fatalf("select: %v", err)
		}
		if failureID != nil {
			t.Errorf("failure_id: got %d, want NULL for a run-level row", *failureID)
		}
		if tokensIn != 9000 {
			t.Errorf("tokens_input: got %d, want 9000", tokensIn)
		}
	})

	t.Run("WriteAgentClassificationMetrics persists tokens and agent metadata", func(t *testing.T) {
		// Column-list regression guard: SQL → DB → SELECT round-trip on the
		// new fields. A drop here silently zeroes the per-summary token-budget
		// rollup that the fan-out cap reads.
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})

		args := WriteAgentClassificationMetricsArgs{
			FailureID: ids[0], SummaryID: summaryID, Iterations: 4, DurationMs: 2200,
			TokensInput: 8400, TokensOutput: 420,
			ModelName: "gpt-4o", EffortLevel: "high", AgentLabel: "screentest-classification",
		}
		if err := store.WriteAgentClassificationMetrics(t.Context(), args); err != nil {
			t.Fatalf("WriteAgentClassificationMetrics: %v", err)
		}

		var (
			tokensIn, tokensOut         int64
			modelName, effort, agentLbl string
		)
		if err := pool.QueryRow(t.Context(),
			`SELECT tokens_input, tokens_output, model_name, effort_level, agent_label
			   FROM screentest_classification_metrics
			  WHERE failure_id = @id AND step = 'agent_classification'`,
			pgx.NamedArgs{"id": ids[0]},
		).Scan(&tokensIn, &tokensOut, &modelName, &effort, &agentLbl); err != nil {
			t.Fatalf("select metrics: %v", err)
		}
		if tokensIn != 8400 || tokensOut != 420 {
			t.Errorf("tokens persisted: got (input=%d output=%d), want (8400, 420)", tokensIn, tokensOut)
		}
		if modelName != "gpt-4o" {
			t.Errorf("model_name persisted: got %q, want gpt-4o", modelName)
		}
		if effort != "high" {
			t.Errorf("effort_level persisted: got %q, want high", effort)
		}
		if agentLbl != "screentest-classification" {
			t.Errorf("agent_label persisted: got %q, want screentest-classification", agentLbl)
		}
	})

	t.Run("WriteAgentClassificationMetrics persists empty-string metadata as '' not NULL", func(t *testing.T) {
		// Empty-string-not-NULL contract: empty means "agent ran, value not
		// exposed by the runtime"; NULL is reserved for non-agent rows. A
		// future flip to *string args could silently invert this.
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})

		args := WriteAgentClassificationMetricsArgs{
			FailureID: ids[0], SummaryID: summaryID, Iterations: 1, DurationMs: 100,
			ModelName: "", EffortLevel: "", AgentLabel: "",
		}
		if err := store.WriteAgentClassificationMetrics(t.Context(), args); err != nil {
			t.Fatalf("WriteAgentClassificationMetrics: %v", err)
		}

		var modelNullable, effortNullable, lblNullable *string
		if err := pool.QueryRow(t.Context(),
			`SELECT model_name, effort_level, agent_label
			   FROM screentest_classification_metrics
			  WHERE failure_id = @id AND step = 'agent_classification'`,
			pgx.NamedArgs{"id": ids[0]},
		).Scan(&modelNullable, &effortNullable, &lblNullable); err != nil {
			t.Fatalf("select metrics: %v", err)
		}
		for _, c := range []struct {
			name string
			got  *string
		}{
			{"model_name", modelNullable},
			{"effort_level", effortNullable},
			{"agent_label", lblNullable},
		} {
			if c.got == nil {
				t.Errorf("%s: persisted as NULL, want empty string", c.name)
			} else if *c.got != "" {
				t.Errorf("%s: got %q, want empty string", c.name, *c.got)
			}
		}
	})

	t.Run("WriteAgentClassificationMetrics retry preserves first-write field values", func(t *testing.T) {
		// First-write-wins contract: a future flip to DO UPDATE would
		// inflate the per-summary cost rollup (retry charges twice) and
		// make metadata non-deterministic.
		truncateClassificationTables(t, t.Context(), pool)
		summaryID, ids := seedFailuresWithStates(t, t.Context(), pool, []string{results.ClassificationStateAgentRunning})

		first := WriteAgentClassificationMetricsArgs{
			FailureID: ids[0], SummaryID: summaryID, Iterations: 3, DurationMs: 1500,
			TokensInput: 100, TokensOutput: 50,
			ModelName: "first-model", EffortLevel: "low", AgentLabel: "screentest-classification",
		}
		if err := store.WriteAgentClassificationMetrics(t.Context(), first); err != nil {
			t.Fatalf("first WriteAgentClassificationMetrics: %v", err)
		}
		retry := WriteAgentClassificationMetricsArgs{
			FailureID: ids[0], SummaryID: summaryID, Iterations: 99, DurationMs: 9999,
			TokensInput: 999, TokensOutput: 888,
			ModelName: "second-model", EffortLevel: "medium", AgentLabel: "different-label",
		}
		if err := store.WriteAgentClassificationMetrics(t.Context(), retry); err != nil {
			t.Fatalf("retry WriteAgentClassificationMetrics: %v", err)
		}

		var (
			iterations             int
			durationMs             int64
			tokensIn, tokensOut    int64
			modelName, effort, lbl string
		)
		if err := pool.QueryRow(t.Context(),
			`SELECT iterations, duration_ms, tokens_input, tokens_output, model_name, effort_level, agent_label
			   FROM screentest_classification_metrics
			  WHERE failure_id = @id AND step = 'agent_classification'`,
			pgx.NamedArgs{"id": ids[0]},
		).Scan(&iterations, &durationMs, &tokensIn, &tokensOut, &modelName, &effort, &lbl); err != nil {
			t.Fatalf("select metrics: %v", err)
		}
		// All seven columns must reflect the FIRST write, not the retry.
		if iterations != 3 {
			t.Errorf("iterations: got %d, want 3 (first-write)", iterations)
		}
		if durationMs != 1500 {
			t.Errorf("duration_ms: got %d, want 1500 (first-write)", durationMs)
		}
		if tokensIn != 100 || tokensOut != 50 {
			t.Errorf("tokens: got (input=%d output=%d), want (100, 50) (first-write)", tokensIn, tokensOut)
		}
		if modelName != "first-model" {
			t.Errorf("model_name: got %q, want first-model (first-write)", modelName)
		}
		if effort != "low" {
			t.Errorf("effort_level: got %q, want low (first-write)", effort)
		}
		if lbl != "screentest-classification" {
			t.Errorf("agent_label: got %q, want screentest-classification (first-write)", lbl)
		}
	})
}

type correctionHistoryEvent struct {
	FailureID                  int64
	OperatorCategory           string
	OriginalCategory           *string
	MappedFromOverrideCategory *string
	Source                     string
	CorrectedBy                string
	CorrectedAt                time.Time
}

// queryCorrectionHistory returns failureID's events in (corrected_at, id)
// order.
func queryCorrectionHistory(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantUUID uuid.UUID, failureID int64) []correctionHistoryEvent {
	t.Helper()
	rows, err := pool.Query(ctx, `
		SELECT failure_id, operator_category, original_category,
		       mapped_from_override_category, source,
		       COALESCE(corrected_by, '') AS corrected_by, corrected_at
		FROM screentest_classification_correction_history
		WHERE tenant_uuid = @tenant_uuid AND failure_id = @failure_id
		ORDER BY corrected_at, id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "failure_id": failureID})
	if err != nil {
		t.Fatalf("query history: %v", err)
	}
	events, err := pgx.CollectRows(rows, pgx.RowToStructByName[correctionHistoryEvent])
	if err != nil {
		t.Fatalf("collect history: %v", err)
	}
	return events
}

// installHistoryInsertFault makes history inserts for failureID fail in the
// database, the only seam that reaches the CTE's history arm. Removed by
// t.Cleanup. The trigger name is fixed, so callers must not run in parallel.
func installHistoryInsertFault(t *testing.T, pool *pgxpool.Pool, failureID int64) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `
		CREATE OR REPLACE FUNCTION test_reject_history_insert() RETURNS trigger AS $$
		BEGIN
			IF NEW.failure_id = TG_ARGV[0]::bigint THEN
				RAISE EXCEPTION 'test fault: history insert rejected for failure %', NEW.failure_id;
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql;`); err != nil {
		t.Fatalf("create fault function: %v", err)
	}
	// DDL can't take bind parameters; strconv.FormatInt emits only digits.
	if _, err := pool.Exec(t.Context(), `
		CREATE TRIGGER test_reject_history_insert_trigger
		BEFORE INSERT ON screentest_classification_correction_history
		FOR EACH ROW EXECUTE FUNCTION test_reject_history_insert(`+strconv.FormatInt(failureID, 10)+`)`); err != nil {
		t.Fatalf("create fault trigger: %v", err)
	}
	t.Cleanup(func() {
		// t.Context() is canceled inside Cleanup.
		if _, err := pool.Exec(context.Background(), `
			DROP TRIGGER IF EXISTS test_reject_history_insert_trigger ON screentest_classification_correction_history;
			DROP FUNCTION IF EXISTS test_reject_history_insert()`); err != nil {
			t.Errorf("drop fault trigger: %v", err)
		}
	})
}

func TestFailureClassificationStore_UpsertCorrections(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	t.Run("inserts a correction row when the failure has none", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		args := UpsertCorrectionArgs{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			OriginalCategory:           nil,
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{args}); err != nil {
			t.Fatalf("UpsertCorrections: %v", err)
		}

		var (
			gotOriginal *string
			gotMapped   string
			gotBy       string
			rowCount    int
		)
		if err := pool.QueryRow(t.Context(), `
			SELECT original_category, mapped_from_override_category, corrected_by
			FROM screentest_classification_corrections
			WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID},
		).Scan(&gotOriginal, &gotMapped, &gotBy); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if gotOriginal != nil {
			t.Errorf("original_category = %v, want NULL", *gotOriginal)
		}
		if gotMapped != results.OverrideCategoryTransientFailure {
			t.Errorf("mapped_from_override_category = %q, want %q", gotMapped, results.OverrideCategoryTransientFailure)
		}
		if gotBy != "alice" {
			t.Errorf("corrected_by = %q, want alice", gotBy)
		}
		if err := pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("row count = %d, want 1", rowCount)
		}

		events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID)
		if len(events) != 1 {
			t.Fatalf("history events = %d, want 1", len(events))
		}
		e := events[0]
		var projOperator string
		var projCorrectedAt time.Time
		if err := pool.QueryRow(t.Context(), `
			SELECT operator_category, corrected_at FROM screentest_classification_corrections
			WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": failureID}).Scan(&projOperator, &projCorrectedAt); err != nil {
			t.Fatalf("scan projection pair: %v", err)
		}
		if e.OperatorCategory != projOperator || e.CorrectedBy != gotBy || e.OriginalCategory != nil ||
			e.MappedFromOverrideCategory == nil || *e.MappedFromOverrideCategory != results.OverrideCategoryTransientFailure ||
			e.Source != correctionSourceOverride || !e.CorrectedAt.Equal(projCorrectedAt) {
			t.Errorf("history event %+v does not mirror the projection row (operator=%q by=%q at=%v)",
				e, projOperator, gotBy, projCorrectedAt)
		}
	})

	t.Run("operator_category persists and refreshes on re-override", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		// First correction: operator labels it GPU — a hardware category the
		// override disposition cannot express.
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("first upsert: %v", err)
		}
		var op *string
		if err := pool.QueryRow(t.Context(),
			`SELECT operator_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&op); err != nil {
			t.Fatalf("first scan: %v", err)
		}
		if op == nil || *op != ClassificationCategoryGPU {
			t.Fatalf("operator_category = %v, want %q", op, ClassificationCategoryGPU)
		}

		// Re-override: a later operator corrects the label to MEMORY.
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryMemory,
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "bob",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("second upsert: %v", err)
		}
		if err := pool.QueryRow(t.Context(),
			`SELECT operator_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&op); err != nil {
			t.Fatalf("second scan: %v", err)
		}
		if op == nil || *op != ClassificationCategoryMemory {
			t.Errorf("operator_category = %v, want %q (latest write wins)", op, ClassificationCategoryMemory)
		}

		events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID)
		if len(events) != 2 {
			t.Fatalf("history events = %d, want 2", len(events))
		}
		if events[0].CorrectedBy != "alice" || events[0].OperatorCategory != ClassificationCategoryGPU {
			t.Errorf("first event = %+v, want alice/GPU preserved", events[0])
		}
		if events[1].CorrectedBy != "bob" || events[1].OperatorCategory != ClassificationCategoryMemory {
			t.Errorf("second event = %+v, want bob/MEMORY appended", events[1])
		}
	})

	t.Run("an entry without an operator category is rejected", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		// A row exists to record a chosen label, so reaching here without one is a
		// caller bug. Asserting the message matters: the column CHECK rejects an
		// empty value too, so a row-count assertion alone passes with this guard
		// removed and proves nothing.
		err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
			FailureID:                  ids[0],
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "bob",
			Source:                     correctionSourceOverride,
		}})
		if err == nil {
			t.Fatal("UpsertCorrections accepted an entry with no operator category")
		}
		if !strings.Contains(err.Error(), "operator category is required") {
			t.Errorf("error = %v, want the caller-side guard; a constraint violation means it was reached via the DB", err)
		}

		var rows int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&rows); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rows != 0 {
			t.Errorf("row count = %d, want 0 — a rejected batch must not write", rows)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, ids[0]); len(events) != 0 {
			t.Errorf("history events = %d, want 0 — a rejected batch must not write", len(events))
		}
	})

	t.Run("a re-correction takes attribution and preserves original_category", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		firstOriginal := "infrastructure"
		first := UpsertCorrectionArgs{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			OriginalCategory:           &firstOriginal,
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{first}); err != nil {
			t.Fatalf("first upsert: %v", err)
		}
		var firstCorrectedAt time.Time
		if err := pool.QueryRow(t.Context(),
			`SELECT corrected_at FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&firstCorrectedAt); err != nil {
			t.Fatalf("first scan: %v", err)
		}

		// Backdate the first write so the second one is unambiguously later:
		// asserting strict advancement on two clock reads is flaky by construction.
		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_classification_corrections
			    SET corrected_at = corrected_at - INTERVAL '1 hour'
			  WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}); err != nil {
			t.Fatalf("backdate first write: %v", err)
		}
		firstCorrectedAt = firstCorrectedAt.Add(-time.Hour)

		// Keep the first original category, apart from normalization.
		secondOriginal := "gpu"
		second := UpsertCorrectionArgs{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryNetwork,
			OriginalCategory:           &secondOriginal,
			MappedFromOverrideCategory: results.OverrideCategoryTestConfigError,
			CorrectedBy:                "bob",
			Source:                     correctionSourceOverride,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{second}); err != nil {
			t.Fatalf("second upsert: %v", err)
		}

		var (
			gotOriginal       *string
			gotMapped         string
			gotBy             string
			secondCorrectedAt time.Time
			rowCount          int
		)
		if err := pool.QueryRow(t.Context(), `
			SELECT original_category, mapped_from_override_category, corrected_by, corrected_at
			FROM screentest_classification_corrections
			WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID},
		).Scan(&gotOriginal, &gotMapped, &gotBy, &secondCorrectedAt); err != nil {
			t.Fatalf("second scan: %v", err)
		}
		if gotOriginal == nil {
			t.Fatal("original_category = NULL, want INFRASTRUCTURE (preserved from first write — audit trail of first disagreement)")
		}
		if *gotOriginal != "INFRASTRUCTURE" {
			t.Errorf("original_category = %q, want INFRASTRUCTURE (preserved from first write — audit trail of first disagreement)", *gotOriginal)
		}
		if gotMapped != results.OverrideCategoryTestConfigError {
			t.Errorf("mapped_from_override_category = %q, want %q (latest write wins)", gotMapped, results.OverrideCategoryTestConfigError)
		}
		if gotBy != "bob" {
			t.Errorf("corrected_by = %q, want bob — he chose the label now stored", gotBy)
		}
		if !secondCorrectedAt.After(firstCorrectedAt) {
			t.Errorf("corrected_at did not advance on an unlabelled re-override: first=%v second=%v", firstCorrectedAt, secondCorrectedAt)
		}

		if err := pool.QueryRow(t.Context(), `SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("row count = %d, want 1 (upsert is unique on failure_id)", rowCount)
		}

		// The backdate only touched the projection; don't compare timestamps.
		events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID)
		if len(events) != 2 {
			t.Fatalf("history events = %d, want 2", len(events))
		}
		if events[0].CorrectedBy != "alice" || events[0].OperatorCategory != ClassificationCategoryGPU ||
			events[0].OriginalCategory == nil || *events[0].OriginalCategory != ClassificationCategoryInfrastructure {
			t.Errorf("first event = %+v, want alice/GPU/INFRASTRUCTURE preserved", events[0])
		}
		if events[1].CorrectedBy != "bob" || events[1].OperatorCategory != ClassificationCategoryNetwork ||
			events[1].OriginalCategory == nil || *events[1].OriginalCategory != ClassificationCategoryGPU {
			t.Errorf("second event = %+v, want bob/NETWORK/GPU appended", events[1])
		}
	})

	// A lowercase caller value must be stored uppercase so agreement compares
	// directly with operator_category.
	t.Run("original_category is upper-cased to match operator_category", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		original := "infrastructure"
		args := UpsertCorrectionArgs{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryInfrastructure,
			OriginalCategory:           &original,
			MappedFromOverrideCategory: results.OverrideCategoryTestConfigError,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{args}); err != nil {
			t.Fatalf("UpsertCorrections: %v", err)
		}

		var gotOriginal, gotOperator *string
		if err := pool.QueryRow(t.Context(),
			`SELECT original_category, operator_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&gotOriginal, &gotOperator); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if gotOriginal == nil {
			t.Fatalf("original_category = NULL, want %q", ClassificationCategoryInfrastructure)
		}
		if *gotOriginal != ClassificationCategoryInfrastructure {
			t.Errorf("original_category = %q, want %q", *gotOriginal, ClassificationCategoryInfrastructure)
		}
		if gotOperator == nil || *gotOriginal != *gotOperator {
			t.Errorf("original_category %v != operator_category %v; a Confirm still reads as a disagreement", gotOriginal, gotOperator)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID); len(events) != 1 ||
			events[0].OriginalCategory == nil || *events[0].OriginalCategory != ClassificationCategoryInfrastructure {
			t.Errorf("history = %+v, want one event with the normalized original_category", events)
		}
	})

	t.Run("empty original_category persists as NULL, not an empty string", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		empty := ""
		args := UpsertCorrectionArgs{
			FailureID:                  failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			OriginalCategory:           &empty,
			MappedFromOverrideCategory: results.OverrideCategoryTestConfigError,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{args}); err != nil {
			t.Fatalf("UpsertCorrections: %v", err)
		}

		var got *string
		if err := pool.QueryRow(t.Context(),
			`SELECT original_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&got); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if got != nil {
			t.Errorf("original_category = %q, want NULL (no classifier had run)", *got)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID); len(events) != 1 ||
			events[0].OriginalCategory != nil {
			t.Errorf("history = %+v, want one event with NULL original_category", events)
		}
	})

	t.Run("a correction recorded before the classifier finished takes a category later", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		failureID := ids[0]

		// The operator answered while the parent still had no failure_category, so
		// there was nothing to record as the classifier's own view.
		first := UpsertCorrectionArgs{
			FailureID:        failureID,
			OperatorCategory: ClassificationCategoryNetwork,
			CorrectedBy:      "alice",
			Source:           correctionSourceDirect,
		}
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{first}); err != nil {
			t.Fatalf("UpsertCorrections: %v", err)
		}
		var afterFirst *string
		if err := pool.QueryRow(t.Context(),
			`SELECT original_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&afterFirst); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if afterFirst != nil {
			t.Fatalf("original_category = %q after the first write, want NULL", *afterFirst)
		}

		// The verdict lands and the operator revisits the row.
		classifier := "infrastructure"
		second := first
		second.OriginalCategory = &classifier
		second.CorrectedBy = "bob"
		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{second}); err != nil {
			t.Fatalf("UpsertCorrections (second): %v", err)
		}

		var got *string
		if err := pool.QueryRow(t.Context(),
			`SELECT original_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&got); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if got == nil {
			t.Fatal("original_category = NULL, want INFRASTRUCTURE; a NULL is an absent anchor, not one worth keeping")
		}
		if *got != ClassificationCategoryInfrastructure {
			t.Errorf("original_category = %q, want %q", *got, ClassificationCategoryInfrastructure)
		}
		// Only the projection heals its anchor; events keep what each write knew.
		events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, failureID)
		if len(events) != 2 {
			t.Fatalf("history events = %d, want 2", len(events))
		}
		if events[0].OriginalCategory != nil {
			t.Errorf("first event original_category = %q, want NULL", *events[0].OriginalCategory)
		}
		if events[1].OriginalCategory == nil || *events[1].OriginalCategory != ClassificationCategoryInfrastructure {
			t.Errorf("second event original_category = %v, want %q", events[1].OriginalCategory, ClassificationCategoryInfrastructure)
		}
	})
}

func TestFailureClassificationStore_UpsertCorrectionsIfUncorrected(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	type correctionRecord struct {
		operatorCategory           *string
		originalCategory           *string
		mappedFromOverrideCategory *string
		correctedBy                string
		correctedAt                time.Time
	}
	readCorrection := func(t *testing.T, tenantUUID uuid.UUID, failureID int64) correctionRecord {
		t.Helper()
		var got correctionRecord
		if err := pool.QueryRow(t.Context(), `
			SELECT operator_category, original_category, mapped_from_override_category, corrected_by, corrected_at
			  FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @failure_id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "failure_id": failureID},
		).Scan(
			&got.operatorCategory,
			&got.originalCategory,
			&got.mappedFromOverrideCategory,
			&got.correctedBy,
			&got.correctedAt,
		); err != nil {
			t.Fatalf("read correction: %v", err)
		}
		return got
	}
	stringPointersEqual := func(a, b *string) bool {
		return a == nil && b == nil || a != nil && b != nil && *a == *b
	}
	assertCorrectionEqual := func(t *testing.T, got, want correctionRecord) {
		t.Helper()
		if !stringPointersEqual(got.operatorCategory, want.operatorCategory) {
			t.Errorf("operator_category = %v, want %v", got.operatorCategory, want.operatorCategory)
		}
		if !stringPointersEqual(got.originalCategory, want.originalCategory) {
			t.Errorf("original_category = %v, want %v", got.originalCategory, want.originalCategory)
		}
		if !stringPointersEqual(got.mappedFromOverrideCategory, want.mappedFromOverrideCategory) {
			t.Errorf("mapped_from_override_category = %v, want %v", got.mappedFromOverrideCategory, want.mappedFromOverrideCategory)
		}
		if got.correctedBy != want.correctedBy {
			t.Errorf("corrected_by = %q, want %q", got.correctedBy, want.correctedBy)
		}
		if !got.correctedAt.Equal(want.correctedAt) {
			t.Errorf("corrected_at = %v, want %v", got.correctedAt, want.correctedAt)
		}
	}

	t.Run("inserts when no correction row exists", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)
		seeded := seedFailureForTenant(t, pool, tenantUUID, "guarded-new-row")
		original := "network"

		if err := store.UpsertCorrectionsIfUncorrected(ctx, []UpsertCorrectionArgs{{
			FailureID:                  seeded.failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			OriginalCategory:           &original,
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "alice",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("UpsertCorrectionsIfUncorrected: %v", err)
		}

		got := readCorrection(t, tenantUUID, seeded.failureID)
		if got.operatorCategory == nil || *got.operatorCategory != ClassificationCategoryGPU {
			t.Errorf("operator_category = %v, want %q", got.operatorCategory, ClassificationCategoryGPU)
		}
		if got.originalCategory == nil || *got.originalCategory != ClassificationCategoryNetwork {
			t.Errorf("original_category = %v, want %q", got.originalCategory, ClassificationCategoryNetwork)
		}
		if got.mappedFromOverrideCategory == nil || *got.mappedFromOverrideCategory != results.OverrideCategoryTransientFailure {
			t.Errorf("mapped_from_override_category = %v, want %q", got.mappedFromOverrideCategory, results.OverrideCategoryTransientFailure)
		}
		if got.correctedBy != "alice" {
			t.Errorf("corrected_by = %q, want alice", got.correctedBy)
		}
	})

	t.Run("labels an existing uncorrected row and preserves its baseline and override source", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)
		seeded := seedFailureForTenant(t, pool, tenantUUID, "guarded-null-row")
		original := "INFRASTRUCTURE"
		correctedAt := time.Date(2020, time.January, 2, 3, 4, 5, 0, time.UTC)
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_classification_corrections
				(tenant_uuid, failure_id, operator_category, original_category, mapped_from_override_category, corrected_by, corrected_at)
			VALUES (@tenant_uuid, @failure_id, NULL, @original_category, @mapped_from_override_category, @corrected_by, @corrected_at)`,
			pgx.NamedArgs{
				"tenant_uuid":                   tenantUUID,
				"failure_id":                    seeded.failureID,
				"original_category":             original,
				"mapped_from_override_category": results.OverrideCategoryTransientFailure,
				"corrected_by":                  "advance-operator",
				"corrected_at":                  correctedAt,
			}); err != nil {
			t.Fatalf("seed uncorrected correction: %v", err)
		}

		newOriginal := "network"
		if err := store.UpsertCorrectionsIfUncorrected(ctx, []UpsertCorrectionArgs{{
			FailureID:        seeded.failureID,
			OperatorCategory: ClassificationCategoryMemory,
			OriginalCategory: &newOriginal,
			CorrectedBy:      "bob",
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("UpsertCorrectionsIfUncorrected: %v", err)
		}

		got := readCorrection(t, tenantUUID, seeded.failureID)
		if got.operatorCategory == nil || *got.operatorCategory != ClassificationCategoryMemory {
			t.Errorf("operator_category = %v, want %q", got.operatorCategory, ClassificationCategoryMemory)
		}
		if got.originalCategory == nil || *got.originalCategory != ClassificationCategoryInfrastructure {
			t.Errorf("original_category = %v, want preserved %q", got.originalCategory, ClassificationCategoryInfrastructure)
		}
		if got.mappedFromOverrideCategory == nil || *got.mappedFromOverrideCategory != results.OverrideCategoryTransientFailure {
			t.Errorf("mapped_from_override_category = %v, want preserved %q", got.mappedFromOverrideCategory, results.OverrideCategoryTransientFailure)
		}
		if got.correctedBy != "bob" {
			t.Errorf("corrected_by = %q, want bob", got.correctedBy)
		}
		if !got.correctedAt.After(correctedAt) {
			t.Errorf("corrected_at = %v, want after %v", got.correctedAt, correctedAt)
		}
	})

	t.Run("rejects an already labeled row without changing any column", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)
		seeded := seedFailureForTenant(t, pool, tenantUUID, "guarded-conflict")
		original := "gpu"
		if err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:                  seeded.failureID,
			OperatorCategory:           ClassificationCategoryNetwork,
			OriginalCategory:           &original,
			MappedFromOverrideCategory: results.OverrideCategoryInfrastructureError,
			CorrectedBy:                "human-operator",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("seed labeled correction: %v", err)
		}
		want := readCorrection(t, tenantUUID, seeded.failureID)

		staleOriginal := "software"
		err := store.UpsertCorrectionsIfUncorrected(ctx, []UpsertCorrectionArgs{{
			FailureID:                  seeded.failureID,
			OperatorCategory:           ClassificationCategoryGPU,
			OriginalCategory:           &staleOriginal,
			MappedFromOverrideCategory: results.OverrideCategoryTestConfigError,
			CorrectedBy:                "stale-operator",
			Source:                     correctionSourceOverride,
		}})
		if !errors.Is(err, ErrCorrectionConflict) {
			t.Fatalf("error = %v, want ErrCorrectionConflict", err)
		}

		assertCorrectionEqual(t, readCorrection(t, tenantUUID, seeded.failureID), want)
	})

	t.Run("rolls back the entire batch when one row is already labeled", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)
		fresh := seedFailureForTenant(t, pool, tenantUUID, "guarded-batch-fresh")
		labeled := seedFailureForTenant(t, pool, tenantUUID, "guarded-batch-labeled")
		original := "memory"
		if err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:        labeled.failureID,
			OperatorCategory: ClassificationCategoryMemory,
			OriginalCategory: &original,
			CorrectedBy:      "human-operator",
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("seed labeled correction: %v", err)
		}
		wantLabeled := readCorrection(t, tenantUUID, labeled.failureID)

		err := store.UpsertCorrectionsIfUncorrected(ctx, []UpsertCorrectionArgs{
			{FailureID: fresh.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "stale-operator", Source: correctionSourceDirect},
			{FailureID: labeled.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "stale-operator", Source: correctionSourceDirect},
		})
		if !errors.Is(err, ErrCorrectionConflict) {
			t.Fatalf("error = %v, want ErrCorrectionConflict", err)
		}

		var freshCount int
		if err := pool.QueryRow(t.Context(), `
			SELECT COUNT(*) FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @failure_id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "failure_id": fresh.failureID},
		).Scan(&freshCount); err != nil {
			t.Fatalf("count fresh correction: %v", err)
		}
		if freshCount != 0 {
			t.Errorf("fresh row count = %d, want 0 after batch conflict", freshCount)
		}
		assertCorrectionEqual(t, readCorrection(t, tenantUUID, labeled.failureID), wantLabeled)
	})
}

// TestFailureClassificationStore_UpsertCorrectionsAtomic proves the batch is
// all-or-nothing: an entry whose failure has no parent row trips the composite
// (tenant_uuid, failure_id) foreign key, and the entries beside it must not
// survive. This is the guarantee UpsertCorrections exists to provide.
func TestFailureClassificationStore_UpsertCorrectionsAtomic(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	good := seedFailureForTenant(t, pool, tenantUUID, "batch-rollback-run")
	const noSuchFailureID = int64(2000000002)

	err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{
		{FailureID: good.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "operator", Source: correctionSourceDirect},
		{FailureID: noSuchFailureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "operator", Source: correctionSourceDirect},
	})
	if err == nil {
		t.Fatal("expected an error when a batch entry references no failure")
	}

	var n int
	if qerr := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": good.failureID}).Scan(&n); qerr != nil {
		t.Fatalf("count corrections: %v", qerr)
	}
	if n != 0 {
		t.Errorf("rows for the valid entry = %d, want 0 (whole statement rejected)", n)
	}
	if events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, good.failureID); len(events) != 0 {
		t.Errorf("history events for the valid entry = %d, want 0 (whole statement rejected)", len(events))
	}

	// "HARDWARE" passes the store check and fails a DB CHECK. Either table's
	// constraint can raise first, so don't assert a name.
	bad := seedFailureForTenant(t, pool, tenantUUID, "batch-rollback-run-check")
	err = store.UpsertCorrections(ctx, []UpsertCorrectionArgs{
		{FailureID: good.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "operator", Source: correctionSourceDirect},
		{FailureID: bad.failureID, OperatorCategory: "HARDWARE", CorrectedBy: "operator", Source: correctionSourceDirect},
	})
	if err == nil {
		t.Fatal("expected an error when a batch entry carries a category outside the vocabulary")
	}
	for _, failureID := range []int64{good.failureID, bad.failureID} {
		if qerr := pool.QueryRow(t.Context(), `
			SELECT COUNT(*) FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": failureID}).Scan(&n); qerr != nil {
			t.Fatalf("count corrections: %v", qerr)
		}
		if n != 0 {
			t.Errorf("rows for failure %d = %d, want 0 (whole statement rejected)", failureID, n)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, failureID); len(events) != 0 {
			t.Errorf("history events for failure %d = %d, want 0 (whole statement rejected)", failureID, len(events))
		}
	}
}

// TestFailureClassificationStore_UpsertCorrectionsDuplicateIDs proves a repeated
// failure ID is rejected before it reaches Postgres, where the same batch would
// raise "ON CONFLICT DO UPDATE command cannot affect row a second time", and
// that nothing is written.
func TestFailureClassificationStore_UpsertCorrectionsDuplicateIDs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seeded := seedFailureForTenant(t, pool, tenantUUID, "batch-duplicate-run")

	err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{
		{FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "alice", Source: correctionSourceDirect},
		{FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryMemory, CorrectedBy: "bob", Source: correctionSourceDirect},
	})
	if err == nil {
		t.Fatal("expected an error for a repeated failure id")
	}

	var n int
	if qerr := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&n); qerr != nil {
		t.Fatalf("count corrections: %v", qerr)
	}
	if n != 0 {
		t.Errorf("rows written = %d, want 0", n)
	}
	if events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, seeded.failureID); len(events) != 0 {
		t.Errorf("history events = %d, want 0 (rejected before Postgres)", len(events))
	}
}

// Bad audit fields must never reach the append-only table.
func TestFailureClassificationStore_UpsertCorrectionsRejectsInvalidArgs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seeded := seedFailureForTenant(t, pool, tenantUUID, "invalid-args-run")

	tests := []struct {
		name    string
		args    UpsertCorrectionArgs
		wantErr string
	}{
		{
			name: "legacy api source label",
			args: UpsertCorrectionArgs{
				FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU,
				CorrectedBy: "alice", Source: "api",
			},
			wantErr: "invalid correction source",
		},
		{
			name: "zero-value source",
			args: UpsertCorrectionArgs{
				FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU,
				CorrectedBy: "alice",
			},
			wantErr: "invalid correction source",
		},
		{
			name: "direct source with an override disposition",
			args: UpsertCorrectionArgs{
				FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU,
				MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
				CorrectedBy:                "alice", Source: correctionSourceDirect,
			},
			wantErr: "incoherent with mapped_from_override_category",
		},
		{
			name: "override source without an override disposition",
			args: UpsertCorrectionArgs{
				FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU,
				CorrectedBy: "alice", Source: correctionSourceOverride,
			},
			wantErr: "incoherent with mapped_from_override_category",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{tt.args})
			if err == nil {
				t.Fatalf("UpsertCorrections accepted %+v", tt.args)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %v, want substring %q", err, tt.wantErr)
			}
			var rows int
			if qerr := pool.QueryRow(t.Context(), `
				SELECT COUNT(*) FROM screentest_classification_corrections
				 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
				pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&rows); qerr != nil {
				t.Fatalf("count corrections: %v", qerr)
			}
			if rows != 0 {
				t.Errorf("projection rows = %d, want 0", rows)
			}
			if events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, seeded.failureID); len(events) != 0 {
				t.Errorf("history events = %d, want 0", len(events))
			}
		})
	}
}

// An empty CorrectedBy stores NULL, which DISTINCT-author counting skips: an
// unknown author contributes ground truth but never a vote.
func TestFailureClassificationStore_UpsertCorrectionsUnknownAuthor(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seeded := seedFailureForTenant(t, pool, tenantUUID, "unknown-author-run")

	for _, author := range []string{"", "op-a"} {
		if err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:        seeded.failureID,
			OperatorCategory: ClassificationCategoryGPU,
			CorrectedBy:      author,
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("upsert (author %q): %v", author, err)
		}
	}

	events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, seeded.failureID)
	if len(events) != 2 {
		t.Fatalf("history events = %d, want 2", len(events))
	}
	if events[0].CorrectedBy != "" || events[1].CorrectedBy != "op-a" {
		t.Errorf("event authors = %q, %q, want unknown then op-a", events[0].CorrectedBy, events[1].CorrectedBy)
	}
	var nullAuthors, distinctAuthors int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FILTER (WHERE corrected_by IS NULL), COUNT(DISTINCT corrected_by)
		FROM screentest_classification_correction_history
		WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&nullAuthors, &distinctAuthors); err != nil {
		t.Fatalf("count authors: %v", err)
	}
	if nullAuthors != 1 {
		t.Errorf("NULL authors = %d, want 1 (empty CorrectedBy stores NULL, not '')", nullAuthors)
	}
	if distinctAuthors != 1 {
		t.Errorf("distinct authors = %d, want 1 (unknown authors carry no vote)", distinctAuthors)
	}
}

// Events are at-least-once, so agreement counts distinct corrected_by, not
// events.
func TestFailureClassificationStore_UpsertCorrectionsCountsDistinctOperators(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seeded := seedFailureForTenant(t, pool, tenantUUID, "distinct-operators-run")

	for _, operator := range []string{"op-a", "op-b", "op-c"} {
		if err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:        seeded.failureID,
			OperatorCategory: ClassificationCategoryGPU,
			CorrectedBy:      operator,
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("upsert by %s: %v", operator, err)
		}
	}

	events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, seeded.failureID)
	if len(events) != 3 {
		t.Fatalf("history events = %d, want 3", len(events))
	}
	var projections, distinctOperators int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&projections); err != nil {
		t.Fatalf("count projections: %v", err)
	}
	if projections != 1 {
		t.Errorf("projection rows = %d, want 1", projections)
	}
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(DISTINCT corrected_by) FROM screentest_classification_correction_history
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&distinctOperators); err != nil {
		t.Fatalf("count distinct operators: %v", err)
	}
	if distinctOperators != 3 {
		t.Errorf("distinct operators = %d, want 3", distinctOperators)
	}
}

// The Atomic test faults the projection arm; this faults the history arm.
func TestFailureClassificationStore_UpsertCorrectionsHistoryFaultRollsBackProjection(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	faulted := seedFailureForTenant(t, pool, tenantUUID, "history-fault-run")
	clean := seedFailureForTenant(t, pool, tenantUUID, "history-fault-clean-run")
	installHistoryInsertFault(t, pool, faulted.failureID)

	err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{
		{FailureID: clean.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "alice", Source: correctionSourceDirect},
		{FailureID: faulted.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "alice", Source: correctionSourceDirect},
	})
	if err == nil {
		t.Fatal("expected an error when the history insert is rejected")
	}

	for _, failureID := range []int64{clean.failureID, faulted.failureID} {
		var rows int
		if qerr := pool.QueryRow(t.Context(), `
			SELECT COUNT(*) FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": failureID}).Scan(&rows); qerr != nil {
			t.Fatalf("count corrections: %v", qerr)
		}
		if rows != 0 {
			t.Errorf("projection rows for failure %d = %d, want 0 — the clean entry must not survive", failureID, rows)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, failureID); len(events) != 0 {
			t.Errorf("history events for failure %d = %d, want 0", failureID, len(events))
		}
	}
}

// Concurrent calls must keep every history event and leave one consistent
// projection row.
func TestFailureClassificationStore_UpsertCorrectionsConcurrentCallsLoseNoHistory(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	seeded := seedFailureForTenant(t, pool, tenantUUID, "concurrent-run")

	writes := []UpsertCorrectionArgs{
		{FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryGPU, CorrectedBy: "op-a", Source: correctionSourceDirect},
		{FailureID: seeded.failureID, OperatorCategory: ClassificationCategoryNetwork, CorrectedBy: "op-b", Source: correctionSourceDirect},
	}
	startCh := make(chan struct{})
	errs := make([]error, len(writes))
	var wg sync.WaitGroup
	for i, w := range writes {
		wg.Add(1)
		go func(i int, w UpsertCorrectionArgs) {
			defer wg.Done()
			<-startCh
			errs[i] = store.UpsertCorrections(ctx, []UpsertCorrectionArgs{w})
		}(i, w)
	}
	close(startCh)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent upsert %d: %v", i, err)
		}
	}

	events := queryCorrectionHistory(t, t.Context(), pool, tenantUUID, seeded.failureID)
	if len(events) != 2 {
		t.Fatalf("history events = %d, want 2 — no event may be lost", len(events))
	}
	seen := map[string]string{}
	for _, e := range events {
		seen[e.CorrectedBy] = e.OperatorCategory
	}
	if seen["op-a"] != ClassificationCategoryGPU || seen["op-b"] != ClassificationCategoryNetwork {
		t.Errorf("events = %v, want both writers' pairs present", seen)
	}

	var projBy, projCategory string
	var projections int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&projections); err != nil {
		t.Fatalf("count projections: %v", err)
	}
	if projections != 1 {
		t.Fatalf("projection rows = %d, want 1", projections)
	}
	if err := pool.QueryRow(t.Context(), `
		SELECT corrected_by, operator_category FROM screentest_classification_corrections
		 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "id": seeded.failureID}).Scan(&projBy, &projCategory); err != nil {
		t.Fatalf("scan projection: %v", err)
	}
	if projCategory != seen[projBy] {
		t.Errorf("projection %s/%s mixes the two writes; the row must be entirely one caller's", projBy, projCategory)
	}
}

func TestFailureClassificationStore_FanOutMethods(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	ctx := t.Context()

	t.Run("MarkUnprocessedFailureTerminal: regex_unmatched -> agent_capped (source=agent)", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexUnmatched})
		if err := store.MarkUnprocessedFailureTerminal(ctx, ids[0], results.ClassificationStateAgentCapped); err != nil {
			t.Fatalf("MarkUnprocessedFailureTerminal: %v", err)
		}
		got := fetchClassification(t, ctx, pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentCapped {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateAgentCapped)
		}
		if got.Source == nil || *got.Source != results.ClassifierSourceAgent {
			t.Errorf("source: got %v, want %q", got.Source, results.ClassifierSourceAgent)
		}
	})

	t.Run("MarkUnprocessedFailureTerminal: regex_unmatched -> budget_exhausted (source NULL)", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexUnmatched})
		if err := store.MarkUnprocessedFailureTerminal(ctx, ids[0], results.ClassificationStateBudgetExhausted); err != nil {
			t.Fatalf("MarkUnprocessedFailureTerminal: %v", err)
		}
		got := fetchClassification(t, ctx, pool, ids[0])
		if got == nil || got.State != results.ClassificationStateBudgetExhausted {
			t.Errorf("state: got %v, want %q", got, results.ClassificationStateBudgetExhausted)
		}
		if got.Source != nil {
			t.Errorf("source: got %v, want NULL", *got.Source)
		}
	})

	t.Run("MarkUnprocessedFailureTerminal: invalid state is rejected", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexUnmatched})
		if err := store.MarkUnprocessedFailureTerminal(ctx, ids[0], results.ClassificationStateAgentClassified); err == nil {
			t.Error("MarkUnprocessedFailureTerminal with agent_classified: got nil error, want rejection")
		}
	})

	t.Run("MarkUnprocessedFailureTerminal: idempotent + no-op on non-regex_unmatched row", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexUnmatched})
		if err := store.MarkUnprocessedFailureTerminal(ctx, ids[0], results.ClassificationStateAgentCapped); err != nil {
			t.Fatalf("first mark: %v", err)
		}
		// Second call finds the row already terminal: no error, state unchanged.
		if err := store.MarkUnprocessedFailureTerminal(ctx, ids[0], results.ClassificationStateBudgetExhausted); err != nil {
			t.Fatalf("second mark (idempotent): %v", err)
		}
		got := fetchClassification(t, ctx, pool, ids[0])
		if got == nil || got.State != results.ClassificationStateAgentCapped {
			t.Errorf("state after idempotent second call: got %v, want unchanged %q", got, results.ClassificationStateAgentCapped)
		}
	})

	t.Run("WriteShadowClassification: writes shadow_agent_category on regex_matched, leaves state", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexMatched})
		if err := store.WriteShadowClassification(ctx, ids[0], "gpu", "nvlink ECC errors in dmesg"); err != nil {
			t.Fatalf("WriteShadowClassification: %v", err)
		}
		got := fetchClassification(t, ctx, pool, ids[0])
		if got == nil || got.ShadowAgentCategory == nil || *got.ShadowAgentCategory != "GPU" {
			t.Errorf("shadow_agent_category: got %v, want GPU", got)
		}
		if got.State != results.ClassificationStateRegexMatched {
			t.Errorf("state: got %q, want unchanged %q", got.State, results.ClassificationStateRegexMatched)
		}
		var reasoning *string
		if err := pool.QueryRow(ctx,
			`SELECT shadow_agent_reasoning FROM screentest_failure_classifications WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&reasoning); err != nil {
			t.Fatalf("read shadow_agent_reasoning: %v", err)
		}
		if reasoning == nil || *reasoning != "nvlink ECC errors in dmesg" {
			t.Errorf("shadow_agent_reasoning: got %v, want %q", reasoning, "nvlink ECC errors in dmesg")
		}
	})

	t.Run("WriteShadowClassification: empty category rejected", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexMatched})
		if err := store.WriteShadowClassification(ctx, ids[0], "", "x"); err == nil {
			t.Error("WriteShadowClassification with empty category: got nil error, want rejection")
		}
	})

	t.Run("WriteShadowClassification: empty reasoning stored as NULL", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexMatched})
		if err := store.WriteShadowClassification(ctx, ids[0], "gpu", ""); err != nil {
			t.Fatalf("WriteShadowClassification with empty reasoning: %v", err)
		}
		var reasoning *string
		if err := pool.QueryRow(ctx,
			`SELECT shadow_agent_reasoning FROM screentest_failure_classifications WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&reasoning); err != nil {
			t.Fatalf("read shadow_agent_reasoning: %v", err)
		}
		if reasoning != nil {
			t.Errorf("shadow_agent_reasoning: got %q, want NULL (empty reasoning collapses via NULLIF)", *reasoning)
		}
	})

	t.Run("WriteShadowClassification: idempotent (IS NULL guard) and no-op on non-regex_matched", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexMatched, results.ClassificationStateRegexUnmatched})
		matchedID, unmatchedID := ids[0], ids[1]
		if err := store.WriteShadowClassification(ctx, matchedID, "gpu", "first-evidence"); err != nil {
			t.Fatalf("first shadow write: %v", err)
		}
		// Second write must not overwrite (shadow_agent_category IS NULL guard).
		if err := store.WriteShadowClassification(ctx, matchedID, "network", "second-evidence"); err != nil {
			t.Fatalf("second shadow write: %v", err)
		}
		got := fetchClassification(t, ctx, pool, matchedID)
		if got == nil || got.ShadowAgentCategory == nil || *got.ShadowAgentCategory != "GPU" {
			t.Errorf("shadow_agent_category after second write: got %v, want unchanged GPU", got)
		}
		// Reasoning is written atomically with category, so the same IS NULL guard
		// protects it from the second-write stomp.
		var reasoning *string
		if err := pool.QueryRow(ctx,
			`SELECT shadow_agent_reasoning FROM screentest_failure_classifications WHERE failure_id = @id`,
			pgx.NamedArgs{"id": matchedID}).Scan(&reasoning); err != nil {
			t.Fatalf("read shadow_agent_reasoning: %v", err)
		}
		if reasoning == nil || *reasoning != "first-evidence" {
			t.Errorf("shadow_agent_reasoning after second write: got %v, want unchanged first-evidence", reasoning)
		}
		// regex_unmatched row is never shadow-written.
		if err := store.WriteShadowClassification(ctx, unmatchedID, "memory", "x"); err != nil {
			t.Fatalf("shadow write on regex_unmatched: %v", err)
		}
		gotUnmatched := fetchClassification(t, ctx, pool, unmatchedID)
		if gotUnmatched == nil || gotUnmatched.ShadowAgentCategory != nil {
			t.Errorf("shadow_agent_category on regex_unmatched row: got %v, want NULL (no-op)", gotUnmatched)
		}
	})

	t.Run("SumAgentClassificationTokensForSummary sums per-failure rows, excludes failure_id NULL", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		summaryID, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateAgentClassified, results.ClassificationStateAgentClassified})
		insertMetricsRow(t, ctx, pool, &ids[0], summaryID, 100, 20)
		insertMetricsRow(t, ctx, pool, &ids[1], summaryID, 300, 80)
		// A run-level (failure_id NULL) row must be excluded from the budget sum.
		insertMetricsRowRunLevel(t, ctx, pool, summaryID, 9999, 9999, "agent_recommendation")

		total, err := store.SumAgentClassificationTokensForSummary(ctx, summaryID)
		if err != nil {
			t.Fatalf("SumAgentClassificationTokensForSummary: %v", err)
		}
		if total != 500 {
			t.Errorf("sum: got %d, want 500 (100+20+300+80, NULL-failure_id row excluded)", total)
		}
	})

	t.Run("SumAgentClassificationTokensForSummary: zero rows -> 0", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		summaryID, _ := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateRegexUnmatched})
		total, err := store.SumAgentClassificationTokensForSummary(ctx, summaryID)
		if err != nil {
			t.Fatalf("SumAgentClassificationTokensForSummary: %v", err)
		}
		if total != 0 {
			t.Errorf("sum with no metric rows: got %d, want 0", total)
		}
	})

	t.Run("GetCanonicalCategoryForFailure returns persisted category, empty when unclassified", func(t *testing.T) {
		truncateClassificationTables(t, ctx, pool)
		_, ids := seedFailuresWithStates(t, ctx, pool, []string{results.ClassificationStateAgentRunning, results.ClassificationStateRegexUnmatched})
		classifiedID, unclassifiedID := ids[0], ids[1]
		// Drive the first failure to a written category via the agent path.
		if err := store.WriteAgentClassification(ctx, WriteAgentClassificationArgs{
			FailureID: classifiedID,
			State:     results.ClassificationStateAgentClassified,
			Category:  "network",
		}); err != nil {
			t.Fatalf("WriteAgentClassification: %v", err)
		}
		cat, err := store.GetCanonicalCategoryForFailure(ctx, classifiedID)
		if err != nil {
			t.Fatalf("GetCanonicalCategoryForFailure: %v", err)
		}
		if cat != "NETWORK" {
			t.Errorf("canonical category: got %q, want NETWORK", cat)
		}
		// Unclassified failure has no failure_category.
		emptyCat, err := store.GetCanonicalCategoryForFailure(ctx, unclassifiedID)
		if err != nil {
			t.Fatalf("GetCanonicalCategoryForFailure (unclassified): %v", err)
		}
		if emptyCat != "" {
			t.Errorf("canonical category for unclassified: got %q, want empty", emptyCat)
		}
	})
}

// TestGetClassificationsForSummaries_EmptyInput proves an empty summaryIDs
// slice returns a nil slice without hitting the database.
func TestGetClassificationsForSummaries_EmptyInput(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	got, err := store.GetClassificationsForSummaries(context.Background(), nil)
	if err != nil {
		t.Fatalf("GetClassificationsForSummaries nil: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("expected empty result, got %d rows", len(got))
	}
}

// TestGetClassificationsForSummaries_BatchAndCasing seeds two summaries with
// one failure each: a regex classification (confidence set, no description)
// and an agent classification (confidence NULL, description set). A third
// failure (summary A) is left unclassified — it must appear with nil Category
// so the renderer knows to skip the chip. The CHECK constraint guarantees
// uppercase storage, so the read and the row builder both return it raw.
func TestGetClassificationsForSummaries_BatchAndCasing(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	ctx := context.Background()

	summaryA, idsA := seedFailuresWithStates(t, ctx, pool, []string{
		"", // unclassified — no classification row
		"", // will be regex-classified below
	})
	if err := store.WriteRegexClassification(ctx, WriteRegexClassificationArgs{
		FailureID:        idsA[1],
		Category:         "gpu",
		Severity:         "high",
		NormalizedReason: "r",
		LikelyRootCause:  "l",
		Confidence:       0.90,
	}); err != nil {
		t.Fatalf("WriteRegexClassification: %v", err)
	}
	summaryB, idsB := seedFailuresWithStates(t, ctx, pool, []string{""})
	if err := store.MarkRegexUnmatched(ctx, idsB[0]); err != nil {
		t.Fatalf("MarkRegexUnmatched: %v", err)
	}
	if _, _, err := store.AcquireAgentLock(ctx, idsB[0], "run-plan-test"); err != nil {
		t.Fatalf("AcquireAgentLock: %v", err)
	}
	if err := store.WriteAgentClassification(ctx, WriteAgentClassificationArgs{
		FailureID:   idsB[0],
		State:       results.ClassificationStateAgentClassified,
		Category:    "NETWORK",
		Description: "packet-drop evidence",
	}); err != nil {
		t.Fatalf("WriteAgentClassification: %v", err)
	}

	got, err := store.GetClassificationsForSummaries(ctx, []int64{summaryA, summaryB})
	if err != nil {
		t.Fatalf("GetClassificationsForSummaries: %v", err)
	}

	byID := make(map[int64]*FailureSummaryClassification, len(got))
	for _, c := range got {
		byID[c.FailureID] = c
	}

	unclassified, ok := byID[idsA[0]]
	if !ok {
		t.Fatal("unclassified failure must appear in results")
	}
	if unclassified.Category != nil {
		t.Errorf("unclassified failure Category = %v, want nil", unclassified.Category)
	}

	regexRow, ok := byID[idsA[1]]
	if !ok {
		t.Fatal("regex-classified failure must appear")
	}
	if regexRow.Category == nil || *regexRow.Category != "GPU" {
		t.Errorf("regex row Category = %v, want %q", regexRow.Category, "GPU")
	}
	if got := newSummaryFailureAnalysis(regexRow, classifierFlags{}, false).Category; got != "GPU" {
		t.Errorf("row builder Category = %q, want GPU", got)
	}
	if regexRow.Confidence == nil {
		t.Error("regex row Confidence must not be nil")
	} else if *regexRow.Confidence != 0.90 {
		t.Errorf("regex row Confidence = %v, want 0.90", *regexRow.Confidence)
	}
	if regexRow.Description != nil {
		t.Errorf("regex row Description must be nil, got %v", regexRow.Description)
	}
	if regexRow.SummaryID != summaryA {
		t.Errorf("regex row SummaryID = %d, want %d", regexRow.SummaryID, summaryA)
	}

	agentRow, ok := byID[idsB[0]]
	if !ok {
		t.Fatal("agent-classified failure must appear")
	}
	if agentRow.Category == nil || *agentRow.Category != "NETWORK" {
		t.Errorf("agent row Category = %v, want the raw stored NETWORK", agentRow.Category)
	}
	if got := newSummaryFailureAnalysis(agentRow, classifierFlags{}, false).Category; got != "NETWORK" {
		t.Errorf("row builder Category = %q, want NETWORK (already-normalized input must pass through)", got)
	}
	if agentRow.Confidence != nil {
		t.Errorf("agent row Confidence must be nil, got %v", agentRow.Confidence)
	}
	if agentRow.Description == nil || *agentRow.Description != "packet-drop evidence" {
		t.Errorf("agent row Description = %v, want packet-drop evidence", agentRow.Description)
	}
	if agentRow.SummaryID != summaryB {
		t.Errorf("agent row SummaryID = %d, want %d", agentRow.SummaryID, summaryB)
	}
}

// TestGetClassificationsForSummaries_TenantIsolation proves the batch read is
// tenant-scoped: a classification written under tenant A is invisible when the
// same query runs under tenant B, even when both share summary IDs.
func TestGetClassificationsForSummaries_TenantIsolation(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)

	tenantA := uuid.New()
	tenantB := uuid.New()
	ctxA := ctxForTenant(t, tenantA)
	ctxB := ctxForTenant(t, tenantB)

	seedA := seedFailureForTenant(t, pool, tenantA, "chips-iso-run-a")
	seedB := seedFailureForTenant(t, pool, tenantB, "chips-iso-run-b")

	if err := store.WriteRegexClassification(ctxA, WriteRegexClassificationArgs{
		FailureID: seedA.failureID, Category: "gpu", Severity: "high",
		Confidence: 0.9,
	}); err != nil {
		t.Fatalf("WriteRegexClassification tenantA: %v", err)
	}

	gotA, err := store.GetClassificationsForSummaries(ctxA, []int64{seedA.summaryID})
	if err != nil {
		t.Fatalf("tenantA query: %v", err)
	}
	if len(gotA) != 1 {
		t.Fatalf("tenantA: expected 1 row, got %d", len(gotA))
	}
	if gotA[0].Category == nil || *gotA[0].Category != "GPU" {
		t.Errorf("tenantA Category = %v, want %q", gotA[0].Category, "GPU")
	}

	gotB, err := store.GetClassificationsForSummaries(ctxB, []int64{seedA.summaryID})
	if err != nil {
		t.Fatalf("tenantB query on tenantA summary: %v", err)
	}
	if len(gotB) != 0 {
		t.Errorf("tenantB must not see tenantA failures, got %d rows", len(gotB))
	}

	gotBOwn, err := store.GetClassificationsForSummaries(ctxB, []int64{seedB.summaryID})
	if err != nil {
		t.Fatalf("tenantB own query: %v", err)
	}
	if len(gotBOwn) != 1 {
		t.Fatalf("tenantB own: expected 1 row, got %d", len(gotBOwn))
	}
	if gotBOwn[0].Category != nil {
		t.Errorf("tenantB unclassified Category must be nil, got %v", gotBOwn[0].Category)
	}
}

// insertMetricsRow inserts one per-failure agent_classification metric row.
func insertMetricsRow(t *testing.T, ctx context.Context, pool *pgxpool.Pool, failureID *int64, summaryID, tokensIn, tokensOut int64) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_classification_metrics
		  (tenant_uuid, failure_id, summary_id, step, tokens_input, tokens_output)
		VALUES (@tenant_uuid, @failure_id, @summary_id, 'agent_classification', @in, @out)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "failure_id": failureID, "summary_id": summaryID, "in": tokensIn, "out": tokensOut}); err != nil {
		t.Fatalf("insert metrics row: %v", err)
	}
}

// insertMetricsRowRunLevel inserts a run-level (failure_id NULL) metric row. The
// step CHECK requires failure_id NULL for non-agent_classification rows.
func insertMetricsRowRunLevel(t *testing.T, ctx context.Context, pool *pgxpool.Pool, summaryID, tokensIn, tokensOut int64, step string) {
	t.Helper()
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_classification_metrics
		  (tenant_uuid, failure_id, summary_id, step, tokens_input, tokens_output)
		VALUES (@tenant_uuid, NULL, @summary_id, @step, @in, @out)`,
		pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "step": step, "in": tokensIn, "out": tokensOut}); err != nil {
		t.Fatalf("insert run-level metrics row: %v", err)
	}
}

func TestGetClassificationsByFailureIDs(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	ctx := context.Background()

	// id0 regex-classified (shadow agent also ran on it); id1 agent-classified
	// (with an evidence sentence); id2 unclassified (no classification row).
	_, ids := seedFailuresWithStates(t, ctx, pool, []string{"regex_matched", "agent_classified", ""})
	regexID, agentID, unclassifiedID := ids[0], ids[1], ids[2]

	if _, err := pool.Exec(ctx, `
		UPDATE screentest_failure_classifications
		   SET shadow_agent_category = @cat, shadow_agent_reasoning = @reason
		 WHERE failure_id = @id`,
		pgx.NamedArgs{"id": regexID, "cat": "GPU", "reason": "intra-node NVLink degradation"}); err != nil {
		t.Fatalf("enrich regex row with shadow: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE screentest_failure_classifications SET description = @desc WHERE failure_id = @id`,
		pgx.NamedArgs{"id": agentID, "desc": "NCCL bandwidth below threshold"}); err != nil {
		t.Fatalf("enrich agent row with description: %v", err)
	}

	got, err := store.GetClassificationsByFailureIDs(ctx, []int64{regexID, agentID, unclassifiedID})
	if err != nil {
		t.Fatalf("GetClassificationsByFailureIDs: %v", err)
	}

	rc, ok := got[regexID]
	if !ok {
		t.Fatalf("expected classification for regex failure %d", regexID)
	}
	if rc.Source == nil || *rc.Source != results.ClassifierSourceRegex {
		t.Errorf("regex row source = %v, want regex", rc.Source)
	}
	if rc.ShadowAgentCategory == nil || *rc.ShadowAgentCategory != "GPU" {
		t.Errorf("shadow category = %v, want GPU", rc.ShadowAgentCategory)
	}
	if rc.ShadowAgentReasoning == nil || *rc.ShadowAgentReasoning != "intra-node NVLink degradation" {
		t.Errorf("shadow reasoning = %v, want the reasoning text", rc.ShadowAgentReasoning)
	}

	ac, ok := got[agentID]
	if !ok {
		t.Fatalf("expected classification for agent failure %d", agentID)
	}
	if ac.Source == nil || *ac.Source != results.ClassifierSourceAgent {
		t.Errorf("agent row source = %v, want agent", ac.Source)
	}
	if ac.Description == nil || *ac.Description != "NCCL bandwidth below threshold" {
		t.Errorf("agent description = %v, want the evidence sentence", ac.Description)
	}

	if _, ok := got[unclassifiedID]; ok {
		t.Errorf("unclassified failure %d should be absent from the map", unclassifiedID)
	}

	empty, err := store.GetClassificationsByFailureIDs(ctx, nil)
	if err != nil {
		t.Fatalf("empty ids: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("empty ids should return empty map, got %d entries", len(empty))
	}
}

// TestGetOperatorCategoriesForFailures covers the read the report accordion uses
// to let an operator's correction outrank the classifier. The two absences it
// has to get right are a failure nobody corrected and a correction carrying no
// label — an advance-only override writes the row with a NULL operator_category,
// and treating that as a category would blank the chip.
func TestGetOperatorCategoriesForFailures(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewFailureClassificationStore(pool)
	tenantUUID := uuid.New()
	ctx := ctxForTenant(t, tenantUUID)

	corrected := seedFailureForTenant(t, pool, tenantUUID, "op-cat-corrected")
	labelless := seedFailureForTenant(t, pool, tenantUUID, "op-cat-labelless")
	untouched := seedFailureForTenant(t, pool, tenantUUID, "op-cat-untouched")

	if err := store.UpsertCorrections(ctx, []UpsertCorrectionArgs{
		{FailureID: corrected.failureID, OperatorCategory: ClassificationCategoryMemory, CorrectedBy: "operator", Source: correctionSourceDirect},
	}); err != nil {
		t.Fatalf("seed corrections: %v", err)
	}
	// The column is nullable and the filter that excludes it is what keeps an
	// unlabelled row out of the few-shot read, so it is seeded directly: no
	// writer produces one.
	if _, err := pool.Exec(ctx, `
		INSERT INTO screentest_classification_corrections
			(tenant_uuid, failure_id, operator_category, corrected_by)
		VALUES (@tenant, @failure, NULL, 'operator')`,
		pgx.NamedArgs{"tenant": tenantUUID, "failure": labelless.failureID}); err != nil {
		t.Fatalf("seed unlabelled correction: %v", err)
	}

	got, err := store.GetOperatorCategoriesForFailures(ctx,
		[]int64{corrected.failureID, labelless.failureID, untouched.failureID})
	if err != nil {
		t.Fatalf("GetOperatorCategoriesForFailures: %v", err)
	}
	if got[corrected.failureID] != ClassificationCategoryMemory {
		t.Errorf("corrected failure category = %q, want %q", got[corrected.failureID], ClassificationCategoryMemory)
	}
	if _, ok := got[labelless.failureID]; ok {
		t.Errorf("a correction with a NULL operator_category must be absent, got %q", got[labelless.failureID])
	}
	if _, ok := got[untouched.failureID]; ok {
		t.Errorf("an uncorrected failure must be absent, got %q", got[untouched.failureID])
	}

	// Another tenant's correction is not this tenant's to read.
	otherTenant := uuid.New()
	if other, oerr := store.GetOperatorCategoriesForFailures(
		ctxForTenant(t, otherTenant), []int64{corrected.failureID}); oerr != nil {
		t.Fatalf("cross-tenant read: %v", oerr)
	} else if len(other) != 0 {
		t.Errorf("cross-tenant read returned %d entries, want 0", len(other))
	}

	empty, err := store.GetOperatorCategoriesForFailures(ctx, nil)
	if err != nil {
		t.Fatalf("empty ids: %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("empty ids should return empty map, got %d entries", len(empty))
	}
}

// seedGroupHistoryNode writes the group-level history row production records
// per node under the group workflow's run. Participation is read from these
// rows, so a fixture seeding only screentest_runs_nodes models a shape no
// orchestration produces.
//
// Hostnames are stored unfolded: nothing folds a history hostname, so the short
// form these rows carry is a producer convention, not an invariant.
func seedGroupHistoryNode(t *testing.T, ctx context.Context, pool *pgxpool.Pool, runID, hostname string) {
	t.Helper()
	phase, group := 1, "group-1"
	if err := history.Insert(ctx, pool, &history.ScreenTestHistory{
		OccurredAt:      time.Now(),
		OrchestrationID: 1,
		PhaseNumber:     &phase,
		PhaseName:       ptr("phase-1"),
		GroupID:         &group,
		Hostname:        &hostname,
		TestKind:        "kind",
		EventType:       history.EventTypeRunning,
		WorkflowID:      "wf-" + runID,
		RunID:           runID,
	}); err != nil {
		t.Fatalf("seed group history for %q: %v", hostname, err)
	}
}
