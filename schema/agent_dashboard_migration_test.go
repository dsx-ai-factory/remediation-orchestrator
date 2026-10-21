// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schema_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

var agentDashboardMaterializedViewNames = [...]string{
	"agent_tool_path_stats",
	"agent_run_duration_stats_overall",
	"agent_run_duration_stats_hourly",
	"agent_choice_stats_hourly",
}

func TestMigrateTo205Through207_TenantScopesAgentDashboardMaterializedViews(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 204)

	startedAt := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	seedAgentDashboardAnalytics(t, pool, tenant.DefaultTenantUUID.String(), "default", "default description", startedAt, 10*time.Minute)
	seedAgentDashboardAnalytics(t, pool, schematest.TestTenantUUID, "tenant", "tenant description", startedAt, 20*time.Minute)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 205)

	assertAgentDashboardMigration205State(t, pool, 2, 15)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 206)

	assertAgentDashboardMigration206State(t, pool)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 207)

	assertAgentDashboardMigration207State(t, pool)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 206)

	assertAgentDashboardMigration206State(t, pool)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 205)

	assertAgentDashboardMigration205State(t, pool, 2, 15)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 204)

	assertMigrationVersion(t, pool, 204)
	assertGlobalAgentDashboardMaterializedViews(t, pool, "")
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_new")
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_old")
	assertGlobalAgentDashboardStats(t, pool, 2, 15)
	refreshAgentDashboardMaterializedViews(t, pool)

	schematest.MigrateTo(t, pool, 207)

	assertAgentDashboardMigration207State(t, pool)
	refreshAgentDashboardMaterializedViews(t, pool)
}

func TestMigrateTo206_PopulatesAgentDashboardMaterializedViewsBeforeSwap(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	schematest.MigrateTo(t, pool, 204)

	startedAt := time.Date(2026, time.July, 1, 12, 0, 0, 0, time.UTC)
	seedAgentDashboardAnalytics(t, pool, tenant.DefaultTenantUUID.String(), "default", "default description", startedAt, 10*time.Minute)
	schematest.MigrateTo(t, pool, 205)
	assertAgentDashboardMaterializedViewsUnpopulated(t, pool, "_new")

	seedAgentDashboardAnalytics(t, pool, schematest.TestTenantUUID, "tenant", "tenant description", startedAt, 20*time.Minute)
	schematest.MigrateTo(t, pool, 206)

	assertAgentDashboardMigration206State(t, pool)

	schematest.MigrateTo(t, pool, 207)
	schematest.MigrateTo(t, pool, 206)
	assertAgentDashboardMaterializedViewsUnpopulated(t, pool, "_old")

	seedAgentDashboardAnalytics(t, pool, tenant.DefaultTenantUUID.String(), "late", "late description", startedAt, 30*time.Minute)
	schematest.MigrateTo(t, pool, 205)

	assertAgentDashboardMigration205State(t, pool, 3, 20)
}

func assertAgentDashboardMigration205State(t *testing.T, pool *pgxpool.Pool, wantRuns int, wantMean float64) {
	t.Helper()
	assertMigrationVersion(t, pool, 205)
	assertGlobalAgentDashboardMaterializedViews(t, pool, "")
	assertTenantAgentDashboardMaterializedViews(t, pool, "_new")
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_old")
	assertGlobalAgentDashboardStats(t, pool, wantRuns, wantMean)
}

func assertAgentDashboardMigration206State(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertMigrationVersion(t, pool, 206)
	assertCanonicalTenantAgentDashboardState(t, pool)
	assertGlobalAgentDashboardMaterializedViews(t, pool, "_old")
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_new")
}

func assertAgentDashboardMigration207State(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertMigrationVersion(t, pool, 207)
	assertCanonicalTenantAgentDashboardState(t, pool)
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_new")
	assertAgentDashboardMaterializedViewsAbsent(t, pool, "_old")
}

func assertCanonicalTenantAgentDashboardState(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	assertTenantAgentDashboardMaterializedViews(t, pool, "")
	assertTenantAgentDashboardStats(t, pool, tenant.DefaultTenantUUID.String(), "default description", 10)
	assertTenantAgentDashboardStats(t, pool, schematest.TestTenantUUID, "tenant description", 20)
}

func seedAgentDashboardAnalytics(t *testing.T, pool *pgxpool.Pool, tenantUUID, suffix, description string, startedAt time.Time, duration time.Duration) {
	t.Helper()
	_, err := pool.Exec(t.Context(), `
		WITH inserted_run AS (
			INSERT INTO agent_runs (
				tenant_uuid, workflow_id, run_id, agent_label, initial_prompt,
				choices, tools, status, started_at, completed_at, final_choice,
				final_description, indexed_by_version, created_at
			) VALUES (
				@tenant_uuid, @workflow_id, @run_id, 'dashboard-test', 'prompt',
				@choices::jsonb, @tools::jsonb, 'COMPLETED', @started_at, @completed_at,
				'DONE', @description, 1, @started_at
			)
			RETURNING id
		)
		INSERT INTO agent_tool_calls (
			agent_run_id, sequence_id, iteration, tool_name, tool_input, tool_output, duration_ms
		)
		SELECT id, 1, 1, 'inspect', 'input', 'output', 10
		FROM inserted_run
	`, pgx.NamedArgs{
		"tenant_uuid":  tenantUUID,
		"workflow_id":  "dashboard-workflow-" + suffix,
		"run_id":       "dashboard-run-" + suffix,
		"choices":      fmt.Sprintf(`{"DONE":%q}`, description),
		"tools":        fmt.Sprintf(`[{"name":"inspect","description":%q}]`, description),
		"started_at":   startedAt,
		"completed_at": startedAt.Add(duration),
		"description":  description,
	})
	if err != nil {
		t.Fatalf("seed Agent dashboard analytics for tenant %s: %v", tenantUUID, err)
	}
}

func assertGlobalAgentDashboardMaterializedViews(t *testing.T, pool *pgxpool.Pool, suffix string) {
	t.Helper()

	toolPathView := "agent_tool_path_stats" + suffix
	toolPathUniqueIndex := "idx_agent_tool_path_stats_unique" + suffix
	toolPathDayIndex := "idx_agent_tool_path_stats_day" + suffix
	toolPathTotalIndex := "idx_agent_tool_path_stats_total" + suffix
	toolPathChoicesIndex := "idx_agent_tool_path_stats_choices" + suffix
	assertAgentDashboardMaterializedView(t, pool, toolPathView,
		"day,tool_path,total_count,choice_counts,tool_descriptions", "",
		map[string]string{
			toolPathUniqueIndex:  fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (day, tool_path)", toolPathUniqueIndex, toolPathView),
			toolPathDayIndex:     fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (day DESC)", toolPathDayIndex, toolPathView),
			toolPathTotalIndex:   fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (total_count DESC)", toolPathTotalIndex, toolPathView),
			toolPathChoicesIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING gin (choice_counts)", toolPathChoicesIndex, toolPathView),
		})

	overallView := "agent_run_duration_stats_overall" + suffix
	overallIndex := "idx_agent_run_duration_stats_overall_id" + suffix
	assertAgentDashboardMaterializedView(t, pool, overallView,
		"id,mean_minutes,p50_minutes,p90_minutes,p95_minutes,total_runs", "",
		map[string]string{
			overallIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (id)", overallIndex, overallView),
		})

	hourlyView := "agent_run_duration_stats_hourly" + suffix
	hourlyBucketIndex := "idx_agent_run_duration_stats_hourly_bucket" + suffix
	hourlyUniqueIndex := "idx_agent_run_duration_stats_hourly_bucket_unique" + suffix
	assertAgentDashboardMaterializedView(t, pool, hourlyView,
		"bucket,mean_minutes,p50_minutes,p90_minutes,p95_minutes,run_count", "",
		map[string]string{
			hourlyBucketIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (bucket)", hourlyBucketIndex, hourlyView),
			hourlyUniqueIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (bucket)", hourlyUniqueIndex, hourlyView),
		})

	choiceView := "agent_choice_stats_hourly" + suffix
	choiceBucketIndex := "idx_agent_choice_stats_hourly_bucket" + suffix
	choiceChoiceIndex := "idx_agent_choice_stats_hourly_choice" + suffix
	choiceUniqueIndex := "idx_agent_choice_stats_hourly_unique" + suffix
	assertAgentDashboardMaterializedView(t, pool, choiceView,
		"bucket,choice,count,description", "",
		map[string]string{
			choiceBucketIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (bucket)", choiceBucketIndex, choiceView),
			choiceChoiceIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (choice)", choiceChoiceIndex, choiceView),
			choiceUniqueIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (bucket, choice)", choiceUniqueIndex, choiceView),
		})
}

func assertTenantAgentDashboardMaterializedViews(t *testing.T, pool *pgxpool.Pool, suffix string) {
	t.Helper()

	toolPathView := "agent_tool_path_stats" + suffix
	toolPathUniqueIndex := "idx_agent_tool_path_stats_unique" + suffix
	toolPathDayIndex := "idx_agent_tool_path_stats_day" + suffix
	toolPathTotalIndex := "idx_agent_tool_path_stats_total" + suffix
	toolPathChoicesIndex := "idx_agent_tool_path_stats_choices" + suffix
	assertAgentDashboardMaterializedView(t, pool, toolPathView,
		"day,tool_path,total_count,choice_counts,tool_descriptions,tenant_uuid", "uuid",
		map[string]string{
			toolPathUniqueIndex:  fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (tenant_uuid, day, tool_path)", toolPathUniqueIndex, toolPathView),
			toolPathDayIndex:     fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (tenant_uuid, day DESC)", toolPathDayIndex, toolPathView),
			toolPathTotalIndex:   fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (tenant_uuid, total_count DESC)", toolPathTotalIndex, toolPathView),
			toolPathChoicesIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING gin (choice_counts)", toolPathChoicesIndex, toolPathView),
		})

	overallView := "agent_run_duration_stats_overall" + suffix
	overallIndex := "idx_agent_run_duration_stats_overall_tenant" + suffix
	assertAgentDashboardMaterializedView(t, pool, overallView,
		"id,mean_minutes,p50_minutes,p90_minutes,p95_minutes,total_runs,tenant_uuid", "uuid",
		map[string]string{
			overallIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (tenant_uuid)", overallIndex, overallView),
		})

	hourlyView := "agent_run_duration_stats_hourly" + suffix
	hourlyIndex := "idx_agent_run_duration_stats_hourly_tenant_bucket" + suffix
	assertAgentDashboardMaterializedView(t, pool, hourlyView,
		"bucket,mean_minutes,p50_minutes,p90_minutes,p95_minutes,run_count,tenant_uuid", "uuid",
		map[string]string{
			hourlyIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (tenant_uuid, bucket)", hourlyIndex, hourlyView),
		})

	choiceView := "agent_choice_stats_hourly" + suffix
	choiceChoiceIndex := "idx_agent_choice_stats_hourly_choice" + suffix
	choiceUniqueIndex := "idx_agent_choice_stats_hourly_unique" + suffix
	assertAgentDashboardMaterializedView(t, pool, choiceView,
		"bucket,choice,count,description,tenant_uuid", "uuid",
		map[string]string{
			choiceChoiceIndex: fmt.Sprintf("CREATE INDEX %s ON public.%s USING btree (tenant_uuid, choice)", choiceChoiceIndex, choiceView),
			choiceUniqueIndex: fmt.Sprintf("CREATE UNIQUE INDEX %s ON public.%s USING btree (tenant_uuid, bucket, choice)", choiceUniqueIndex, choiceView),
		})
}

func assertAgentDashboardMaterializedView(t *testing.T, pool *pgxpool.Pool, viewName, wantColumns, wantTenantType string, wantIndexes map[string]string) {
	t.Helper()

	var relationKind string
	var columns string
	var tenantType string
	if err := pool.QueryRow(t.Context(), `
		SELECT
			c.relkind::text,
			string_agg(a.attname, ',' ORDER BY a.attnum),
			COALESCE(max(format_type(a.atttypid, a.atttypmod)) FILTER (WHERE a.attname = 'tenant_uuid'), '')
		FROM pg_class c
		JOIN pg_attribute a
		  ON a.attrelid = c.oid
		 AND a.attnum > 0
		 AND NOT a.attisdropped
		WHERE c.oid = to_regclass(@view_name)
		GROUP BY c.relkind
	`, pgx.NamedArgs{"view_name": viewName}).Scan(&relationKind, &columns, &tenantType); err != nil {
		t.Fatalf("query %s contract: %v", viewName, err)
	}
	if relationKind != "m" {
		t.Fatalf("%s relation kind = %q, want materialized view", viewName, relationKind)
	}
	if columns != wantColumns {
		t.Fatalf("%s columns = %q, want %q", viewName, columns, wantColumns)
	}
	if tenantType != wantTenantType {
		t.Fatalf("%s tenant_uuid type = %q, want %q", viewName, tenantType, wantTenantType)
	}

	rows, err := pool.Query(t.Context(), `
		SELECT index_class.relname, index_catalog.indisvalid, index_catalog.indisready,
		       pg_get_indexdef(index_catalog.indexrelid)
		FROM pg_index index_catalog
		JOIN pg_class index_class ON index_class.oid = index_catalog.indexrelid
		WHERE index_catalog.indrelid = @view_name::regclass
		ORDER BY index_class.relname
	`, pgx.NamedArgs{"view_name": viewName})
	if err != nil {
		t.Fatalf("query %s indexes: %v", viewName, err)
	}
	defer rows.Close()

	gotIndexes := make(map[string]string, len(wantIndexes))
	for rows.Next() {
		var indexName string
		var valid bool
		var ready bool
		var definition string
		if err := rows.Scan(&indexName, &valid, &ready, &definition); err != nil {
			t.Fatalf("scan %s index: %v", viewName, err)
		}
		if !valid || !ready {
			t.Fatalf("%s valid = %t, ready = %t; want true, true", indexName, valid, ready)
		}
		gotIndexes[indexName] = definition
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s indexes: %v", viewName, err)
	}
	if len(gotIndexes) != len(wantIndexes) {
		t.Fatalf("%s index count = %d, want %d: %v", viewName, len(gotIndexes), len(wantIndexes), gotIndexes)
	}
	for indexName, wantDefinition := range wantIndexes {
		definition, ok := gotIndexes[indexName]
		if !ok {
			t.Fatalf("%s index missing from %s", indexName, viewName)
		}
		if definition != wantDefinition {
			t.Fatalf("%s definition = %q, want %q", indexName, definition, wantDefinition)
		}
	}
}

func assertAgentDashboardMaterializedViewsAbsent(t *testing.T, pool *pgxpool.Pool, suffix string) {
	t.Helper()
	for _, baseName := range agentDashboardMaterializedViewNames {
		relationName := baseName + suffix
		var exists bool
		if err := pool.QueryRow(t.Context(), `
			SELECT to_regclass(@relation_name) IS NOT NULL
		`, pgx.NamedArgs{"relation_name": relationName}).Scan(&exists); err != nil {
			t.Fatalf("query %s existence: %v", relationName, err)
		}
		if exists {
			t.Fatalf("%s exists, want absent", relationName)
		}
	}
}

func assertAgentDashboardMaterializedViewsUnpopulated(t *testing.T, pool *pgxpool.Pool, suffix string) {
	t.Helper()
	for _, baseName := range agentDashboardMaterializedViewNames {
		viewName := baseName + suffix
		var populated bool
		if err := pool.QueryRow(t.Context(), `
			SELECT relispopulated
			FROM pg_class
			WHERE oid = to_regclass(@view_name)
			  AND relkind = 'm'
		`, pgx.NamedArgs{"view_name": viewName}).Scan(&populated); err != nil {
			t.Fatalf("query %s populated state: %v", viewName, err)
		}
		if populated {
			t.Fatalf("%s is populated, want unpopulated", viewName)
		}
	}
}

func assertTenantAgentDashboardStats(t *testing.T, pool *pgxpool.Pool, tenantUUID, description string, durationMinutes float64) {
	t.Helper()

	var toolTotal int
	var choiceCount int
	var toolDescription string
	if err := pool.QueryRow(t.Context(), `
		SELECT total_count, (choice_counts->>'DONE')::int, tool_descriptions->>'inspect'
		FROM agent_tool_path_stats
		WHERE tenant_uuid = @tenant_uuid
		  AND tool_path = 'inspect'
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&toolTotal, &choiceCount, &toolDescription); err != nil {
		t.Fatalf("query Agent tool path stats for tenant %s: %v", tenantUUID, err)
	}
	if toolTotal != 1 || choiceCount != 1 || toolDescription != description {
		t.Fatalf("Agent tool path stats for tenant %s = total %d, choice count %d, description %q; want 1, 1, %q", tenantUUID, toolTotal, choiceCount, toolDescription, description)
	}

	var overallID int
	var overallMean float64
	var overallRuns int
	if err := pool.QueryRow(t.Context(), `
		SELECT id, mean_minutes, total_runs
		FROM agent_run_duration_stats_overall
		WHERE tenant_uuid = @tenant_uuid
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&overallID, &overallMean, &overallRuns); err != nil {
		t.Fatalf("query Agent overall duration stats for tenant %s: %v", tenantUUID, err)
	}
	if overallID != 1 || overallMean != durationMinutes || overallRuns != 1 {
		t.Fatalf("Agent overall duration stats for tenant %s = id %d, mean %.2f, runs %d; want 1, %.2f, 1", tenantUUID, overallID, overallMean, overallRuns, durationMinutes)
	}

	var hourlyMean float64
	var hourlyRuns int
	if err := pool.QueryRow(t.Context(), `
		SELECT mean_minutes, run_count
		FROM agent_run_duration_stats_hourly
		WHERE tenant_uuid = @tenant_uuid
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&hourlyMean, &hourlyRuns); err != nil {
		t.Fatalf("query Agent hourly duration stats for tenant %s: %v", tenantUUID, err)
	}
	if hourlyMean != durationMinutes || hourlyRuns != 1 {
		t.Fatalf("Agent hourly duration stats for tenant %s = mean %.2f, runs %d; want %.2f, 1", tenantUUID, hourlyMean, hourlyRuns, durationMinutes)
	}

	var gotChoiceCount int
	var gotChoiceDescription string
	if err := pool.QueryRow(t.Context(), `
		SELECT count, description
		FROM agent_choice_stats_hourly
		WHERE tenant_uuid = @tenant_uuid
		  AND choice = 'DONE'
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&gotChoiceCount, &gotChoiceDescription); err != nil {
		t.Fatalf("query Agent choice stats for tenant %s: %v", tenantUUID, err)
	}
	if gotChoiceCount != 1 || gotChoiceDescription != description {
		t.Fatalf("Agent choice stats for tenant %s = count %d, description %q; want 1, %q", tenantUUID, gotChoiceCount, gotChoiceDescription, description)
	}
}

func assertGlobalAgentDashboardStats(t *testing.T, pool *pgxpool.Pool, wantRuns int, wantMean float64) {
	t.Helper()

	var toolTotal int
	var choiceCount int
	if err := pool.QueryRow(t.Context(), `
		SELECT total_count, (choice_counts->>'DONE')::int
		FROM agent_tool_path_stats
		WHERE tool_path = 'inspect'
	`).Scan(&toolTotal, &choiceCount); err != nil {
		t.Fatalf("query global Agent tool path stats: %v", err)
	}
	if toolTotal != wantRuns || choiceCount != wantRuns {
		t.Fatalf("global Agent tool path stats = total %d, choice count %d; want %d, %d", toolTotal, choiceCount, wantRuns, wantRuns)
	}

	var overallID int
	var overallMean float64
	var overallRuns int
	if err := pool.QueryRow(t.Context(), `
		SELECT id, mean_minutes, total_runs
		FROM agent_run_duration_stats_overall
	`).Scan(&overallID, &overallMean, &overallRuns); err != nil {
		t.Fatalf("query global Agent overall duration stats: %v", err)
	}
	if overallID != 1 || overallMean != wantMean || overallRuns != wantRuns {
		t.Fatalf("global Agent overall duration stats = id %d, mean %.2f, runs %d; want 1, %.2f, %d", overallID, overallMean, overallRuns, wantMean, wantRuns)
	}

	var hourlyMean float64
	var hourlyRuns int
	if err := pool.QueryRow(t.Context(), `
		SELECT mean_minutes, run_count
		FROM agent_run_duration_stats_hourly
	`).Scan(&hourlyMean, &hourlyRuns); err != nil {
		t.Fatalf("query global Agent hourly duration stats: %v", err)
	}
	if hourlyMean != wantMean || hourlyRuns != wantRuns {
		t.Fatalf("global Agent hourly duration stats = mean %.2f, runs %d; want %.2f, %d", hourlyMean, hourlyRuns, wantMean, wantRuns)
	}

	var gotChoiceCount int
	if err := pool.QueryRow(t.Context(), `
		SELECT count
		FROM agent_choice_stats_hourly
		WHERE choice = 'DONE'
	`).Scan(&gotChoiceCount); err != nil {
		t.Fatalf("query global Agent choice stats: %v", err)
	}
	if gotChoiceCount != wantRuns {
		t.Fatalf("global Agent choice count = %d, want %d", gotChoiceCount, wantRuns)
	}
}

func refreshAgentDashboardMaterializedViews(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, viewName := range agentDashboardMaterializedViewNames {
		query := "REFRESH MATERIALIZED VIEW CONCURRENTLY " + pgx.Identifier{viewName}.Sanitize()
		if _, err := pool.Exec(t.Context(), query); err != nil {
			t.Fatalf("refresh %s: %v", viewName, err)
		}
	}
}
