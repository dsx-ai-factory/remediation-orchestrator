// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// TestPrismTraceStore_Filters covers the list filters against a shared database.
// Each subtest seeds its own tenant and reads through ctxForTenant, so the
// tenant predicate keeps them from seeing each other's rows.
func TestPrismTraceStore_Filters(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewRunAnalysisStore(pool)

	t.Run("regex and exact match", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)

		alphaRunID := uuid.NewString()
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID:     "screen-test-alpha-snst",
			childRunID:     alphaRunID,
			hostnames:      []string{"node-01", "node-02"},
			status:         "completed",
			recommendation: RunRecommendationHold,
		})
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID:     "screen-test-beta-mnst",
			childRunID:     uuid.NewString(),
			hostnames:      []string{"node-11"},
			status:         "failed",
			recommendation: RunRecommendationRetest,
		})
		tests := []struct {
			name    string
			filters PrismTraceFilters
			want    int
		}{
			{name: "no filters", want: 2},
			{name: "workflow regex matches one", filters: PrismTraceFilters{Workflow: "beta"}, want: 1},
			{name: "workflow regex is case-insensitive", filters: PrismTraceFilters{Workflow: "BETA"}, want: 1},
			{name: "workflow regex matches many", filters: PrismTraceFilters{Workflow: "snst$"}, want: 1},
			{name: "workflow regex matches none", filters: PrismTraceFilters{Workflow: "^nomatch"}, want: 0},
			{name: "hostname regex", filters: PrismTraceFilters{Hostname: "node-1"}, want: 1},
			// Both directions: the negative alone would also pass against a
			// predicate reading the wrong column, since every filter matches
			// nothing on a nonexistent value.
			{name: "run id matches its own row", filters: PrismTraceFilters{RunID: alphaRunID}, want: 1},
			{name: "run id matches nothing", filters: PrismTraceFilters{RunID: "^no-such-run$"}, want: 0},
			{name: "hostname regex spans array", filters: PrismTraceFilters{Hostname: "node-02"}, want: 1},
			{name: "verdict exact", filters: PrismTraceFilters{Verdicts: []string{RunRecommendationHold}}, want: 1},
			{name: "status exact", filters: PrismTraceFilters{Statuses: []string{"failed"}}, want: 1},
			// Multi-select: several values widen the set.
			{name: "two statuses", filters: PrismTraceFilters{Statuses: []string{"completed", "failed"}}, want: 2},
			{name: "two verdicts", filters: PrismTraceFilters{Verdicts: []string{RunRecommendationHold, RunRecommendationRetest}}, want: 2},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{Filters: tt.filters})
				if err != nil {
					t.Fatalf("ListPrismTraceRows: %v", err)
				}
				if total != tt.want || len(rows) != tt.want {
					t.Errorf("got %d rows (total %d), want %d", len(rows), total, tt.want)
				}
			})
		}
	})

	// The multi-select test-type filter: one type, several types, and the empty
	// case meaning "all".
	t.Run("test type multi select", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)

		for _, testType := range []string{results.TestTypeSNST, results.TestTypeSNST, results.TestTypeMNST, results.TestTypeWLST} {
			seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
				workflowID: "wf-" + testType,
				childRunID: uuid.NewString(),
				hostnames:  []string{"node-01"},
				testType:   testType,
				status:     "completed",
			})
		}

		tests := []struct {
			name  string
			types []string
			want  int
		}{
			{name: "empty means all", types: nil, want: 4},
			{name: "single type", types: []string{results.TestTypeSNST}, want: 2},
			{name: "two types", types: []string{results.TestTypeMNST, results.TestTypeWLST}, want: 2},
			{name: "type with no rows", types: []string{results.TestTypeMRST}, want: 0},
			{name: "all four types", types: []string{
				results.TestTypeSNST, results.TestTypeMNST, results.TestTypeMRST, results.TestTypeWLST,
			}, want: 4},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				rows, total, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
					Filters: PrismTraceFilters{TestTypes: tt.types},
				})
				if err != nil {
					t.Fatalf("ListPrismTraceRows: %v", err)
				}
				if total != tt.want || len(rows) != tt.want {
					t.Errorf("got %d rows (total %d), want %d", len(rows), total, tt.want)
				}
			})
		}
	})

	// The hostname filter runs per element. Joining the array into "a,b" first
	// would make an anchored pattern unmatchable on any multi-node run.
	t.Run("anchored hostname matches one node of several", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-anchored", childRunID: uuid.NewString(),
			hostnames: []string{"node-01", "node-02"},
			status:    "completed",
		})

		for _, tt := range []struct {
			name    string
			pattern string
			want    int
		}{
			{name: "anchored on the first node", pattern: "^node-01$", want: 1},
			{name: "anchored on a later node", pattern: "^node-02$", want: 1},
			{name: "anchored on a node not in the group", pattern: "^node-03$", want: 0},
			// Only matches once the array is flattened to "node-01,node-02".
			{name: "a pattern spanning the separator matches nothing", pattern: "01,node", want: 0},
		} {
			t.Run(tt.name, func(t *testing.T) {
				rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
					Filters: PrismTraceFilters{Hostname: tt.pattern},
				})
				if err != nil {
					t.Fatalf("ListPrismTraceRows: %v", err)
				}
				if len(rows) != tt.want {
					t.Errorf("hostname %q matched %d rows, want %d", tt.pattern, len(rows), tt.want)
				}
			})
		}
	})

	t.Run("verdict no_verdict", func(t *testing.T) {
		tenantUUID := uuid.New()
		ctx := ctxForTenant(t, tenantUUID)

		// Analyzed, with a recommendation — must not match no_verdict.
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-recommended", childRunID: uuid.NewString(), hostnames: []string{"node-01"},
			status: "completed", recommendation: RunRecommendationHold,
		})
		// Analyzed, but the analysis failed before reaching a recommendation.
		seedPrismTraceRow(t, pool, tenantUUID, prismSeed{
			workflowID: "wf-failed-analysis", childRunID: uuid.NewString(), hostnames: []string{"node-02"},
			status: runAnalysisStatusFailed,
		})

		rows, _, err := store.ListPrismTraceRows(ctx, ListPrismTraceRowsOptions{
			Filters: PrismTraceFilters{Verdicts: []string{PrismTraceFilterNoVerdict}},
		})
		if err != nil {
			t.Fatalf("ListPrismTraceRows verdict=no_verdict: %v", err)
		}
		if len(rows) != 1 || rows[0].WorkflowID != "wf-failed-analysis" {
			t.Errorf("verdict=no_verdict returned %d rows, want only the analyzed-without-verdict row", len(rows))
		}
	})
}
