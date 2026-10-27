// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestCaptureCorrectionsAfterOverride(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	t.Run("writes one correction per failure with the mapped column values", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{"", ""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTransientFailure, ClassificationCategoryGPU, "alice")

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = ANY(@ids)`,
			pgx.NamedArgs{"ids": ids}).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 2 {
			t.Fatalf("row count = %d, want 2 (one per failure)", rowCount)
		}

		// Assert mapped values reach the table for both failures so a regression
		// that drops the override reason or the performedBy arg fails this subtest.
		rows, err := pool.Query(t.Context(), `
			SELECT failure_id, mapped_from_override_category, corrected_by
			FROM screentest_classification_corrections
			WHERE failure_id = ANY(@ids)
			ORDER BY failure_id`,
			pgx.NamedArgs{"ids": ids})
		if err != nil {
			t.Fatalf("select: %v", err)
		}
		defer rows.Close()
		seen := 0
		for rows.Next() {
			var failureID int64
			var mapped, by string
			if err := rows.Scan(&failureID, &mapped, &by); err != nil {
				t.Fatalf("scan: %v", err)
			}
			if mapped != results.OverrideCategoryTransientFailure {
				t.Errorf("failure %d mapped_from_override_category = %q, want %q", failureID, mapped, results.OverrideCategoryTransientFailure)
			}
			if by != "alice" {
				t.Errorf("failure %d corrected_by = %q, want alice", failureID, by)
			}
			seen++
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("rows iter: %v", err)
		}
		if seen != 2 {
			t.Errorf("scanned %d rows, want 2", seen)
		}
	})

	t.Run("multi-result fan-out writes one correction per failure across results", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{"", ""})

		// Manually create a second result + two more failures so we exercise
		// the outer for-each-override loop with len(overrides) == 2.
		var summaryID, firstResultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT r.summary_id, f.result_id FROM screentest_test_failures f
			 JOIN screentest_run_results r ON r.id = f.result_id WHERE f.id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&summaryID, &firstResultID); err != nil {
			t.Fatalf("recover ids: %v", err)
		}
		var secondResultID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'second-suite', '', @status)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&secondResultID); err != nil {
			t.Fatalf("seed second result: %v", err)
		}
		secondFailureIDs := make([]int64, 0, 2)
		for i := 0; i < 2; i++ {
			var fid int64
			if err := pool.QueryRow(t.Context(), `
				INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
				VALUES (@tenant_uuid, @result_id, @test_name, 'err')
				RETURNING id`,
				pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": secondResultID, "test_name": "second-test"}).Scan(&fid); err != nil {
				t.Fatalf("seed second-result failure: %v", err)
			}
			secondFailureIDs = append(secondFailureIDs, fid)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{
			{ID: 1, ResultID: &firstResultID},
			{ID: 2, ResultID: &secondResultID},
		}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryInfrastructureError, ClassificationCategoryGPU, "alice")

		var rowCount int
		allFailureIDs := append(append([]int64{}, ids...), secondFailureIDs...)
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = ANY(@ids)`,
			pgx.NamedArgs{"ids": allFailureIDs}).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 4 {
			t.Errorf("row count = %d, want 4 (two failures per result × two results)", rowCount)
		}
		for _, fid := range allFailureIDs {
			if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, fid); len(events) != 1 ||
				events[0].Source != correctionSourceOverride ||
				events[0].MappedFromOverrideCategory == nil ||
				*events[0].MappedFromOverrideCategory != results.OverrideCategoryInfrastructureError {
				t.Errorf("history for failure %d = %+v, want one override-sourced event carrying the disposition", fid, events)
			}
		}
	})

	t.Run("a result whose write fails keeps siblings' atomic pairs and gets neither row", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		firstFailureID := ids[0]

		var summaryID, firstResultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT r.summary_id, f.result_id FROM screentest_test_failures f
			 JOIN screentest_run_results r ON r.id = f.result_id WHERE f.id = @id`,
			pgx.NamedArgs{"id": firstFailureID}).Scan(&summaryID, &firstResultID); err != nil {
			t.Fatalf("recover ids: %v", err)
		}
		var secondResultID, secondFailureID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'second-suite', '', @status)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusFailed}).Scan(&secondResultID); err != nil {
			t.Fatalf("seed second result: %v", err)
		}
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_test_failures (tenant_uuid, result_id, test_name, error_message)
			VALUES (@tenant_uuid, @result_id, 'second-test', 'err')
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "result_id": secondResultID}).Scan(&secondFailureID); err != nil {
			t.Fatalf("seed second-result failure: %v", err)
		}
		installHistoryInsertFault(t, pool, secondFailureID)

		// The test module has no metrics; without a reader the counter stays 0.
		reader := sdkmetric.NewManualReader()
		meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
		metrics, err := initMetrics(meter, "test-dc")
		if err != nil {
			t.Fatalf("initMetrics: %v", err)
		}
		m := newCaptureCorrectionsTestModule(t, pool, true)
		m.metrics = metrics

		overrides := []*results.ScreentestOverride{
			{ID: 1, ResultID: &firstResultID},
			{ID: 2, ResultID: &secondResultID},
		}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryInfrastructureError, ClassificationCategoryGPU, "alice")

		var firstRows int
		if err := pool.QueryRow(t.Context(), `
			SELECT COUNT(*) FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": firstFailureID}).Scan(&firstRows); err != nil {
			t.Fatalf("count first-result rows: %v", err)
		}
		if firstRows != 1 {
			t.Errorf("first-result projection rows = %d, want 1 (capture is per result, not per action)", firstRows)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, firstFailureID); len(events) != 1 ||
			events[0].Source != correctionSourceOverride {
			t.Errorf("first-result history = %+v, want one override-sourced event", events)
		}
		var secondRows int
		if err := pool.QueryRow(t.Context(), `
			SELECT COUNT(*) FROM screentest_classification_corrections
			 WHERE tenant_uuid = @tenant_uuid AND failure_id = @id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "id": secondFailureID}).Scan(&secondRows); err != nil {
			t.Fatalf("count second-result rows: %v", err)
		}
		if secondRows != 0 {
			t.Errorf("failed-result projection rows = %d, want 0", secondRows)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, secondFailureID); len(events) != 0 {
			t.Errorf("failed-result history events = %d, want 0", len(events))
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &rm); err != nil {
			t.Fatalf("collect: %v", err)
		}
		var upsertOverride int64
		for _, sm := range rm.ScopeMetrics {
			for _, md := range sm.Metrics {
				if md.Name != MetricCorrectionsWriteErrors {
					continue
				}
				sum, ok := md.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("errors: expected Sum[int64], got %T", md.Data)
				}
				for _, dp := range sum.DataPoints {
					kind, _ := dp.Attributes.Value("error_kind")
					src, _ := dp.Attributes.Value("source")
					if kind.AsString() == correctionErrorUpsert && src.AsString() == correctionSourceOverride {
						upsertOverride += dp.Value
					}
				}
			}
		}
		if upsertOverride != 1 {
			t.Errorf("upsert_error/override = %d, want 1", upsertOverride)
		}
	})

	t.Run("nil ResultID overrides are skipped without affecting siblings", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{
			{ID: 1, ResultID: nil},
			{ID: 2, ResultID: &resultID},
		}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryOther, ClassificationCategoryGPU, "alice")

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections`).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 1 {
			t.Errorf("row count = %d, want 1 (only the non-nil ResultID write)", rowCount)
		}
	})

	t.Run("result with zero failures is a no-op", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)

		runID := "no-failures-run"
		if _, err := pool.Exec(t.Context(),
			`INSERT INTO screentest_runs (tenant_uuid, workflow_id, run_id, script_name, entrypoint_name, node_selection, max_parallel_tests)
			 VALUES (@tenant_uuid, @workflow_id, @run_id, 'test.star', 'fn', '{}'::jsonb, 1)`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "workflow_id": "wf-" + runID, "run_id": runID}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		var summaryID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_summaries (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, now(), '1.0.2', @test_type, 's3://test/r.json', false)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "run_id": runID, "test_type": results.TestTypeSNST}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		var resultID int64
		if err := pool.QueryRow(t.Context(), `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, 'no-failures-suite', '', @status)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenant.DefaultTenantUUID, "summary_id": summaryID, "status": results.StatusPassed}).Scan(&resultID); err != nil {
			t.Fatalf("seed result: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTransientFailure, ClassificationCategoryGPU, "alice")

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections`).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 0 {
			t.Errorf("row count = %d, want 0 (no failures under the result)", rowCount)
		}
	})

	t.Run("disabled flag writes nothing", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, false)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryOther, "", "alice")

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections`).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 0 {
			t.Errorf("row count = %d, want 0 (flag disabled)", rowCount)
		}
	})

	t.Run("empty override_category logs and writes nothing", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, "", "", "alice")

		var rowCount int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections`).Scan(&rowCount); err != nil {
			t.Fatalf("count: %v", err)
		}
		if rowCount != 0 {
			t.Errorf("row count = %d, want 0 (empty override_category should short-circuit)", rowCount)
		}
	})

	t.Run("missing performed_by records the label with an unknown author", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTransientFailure, ClassificationCategoryGPU, store.DefaultUser)

		var correctedBy *string
		if err := pool.QueryRow(t.Context(),
			`SELECT corrected_by FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&correctedBy); err != nil {
			t.Fatalf("read corrected_by: %v", err)
		}
		if correctedBy != nil {
			t.Errorf("corrected_by = %q, want NULL (the placeholder is not an identity)", *correctedBy)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant.DefaultTenantUUID, ids[0]); len(events) != 1 ||
			events[0].CorrectedBy != "" {
			t.Errorf("history = %+v, want one event with an unknown author", events)
		}
	})

	t.Run("populated parent failure_category reaches original_category upper-cased", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_test_failures SET failure_category = 'INFRASTRUCTURE' WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}); err != nil {
			t.Fatalf("set failure_category: %v", err)
		}
		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTestConfigError, ClassificationCategoryGPU, "alice")

		var got *string
		if err := pool.QueryRow(t.Context(),
			`SELECT original_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&got); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if got == nil {
			t.Fatalf("original_category = NULL, want %q", ClassificationCategoryInfrastructure)
		}
		if *got != ClassificationCategoryInfrastructure {
			t.Errorf("original_category = %q, want %q", *got, ClassificationCategoryInfrastructure)
		}
	})

	t.Run("operator_category is persisted when the operator supplies a label", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		// Override disposition is transient, but the operator's real judgment is
		// GPU — a hardware category the override disposition can never express.
		// operator_category is captured independently of the disposition.
		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTransientFailure, ClassificationCategoryGPU, "alice")

		var operatorCat *string
		if err := pool.QueryRow(t.Context(),
			`SELECT operator_category FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&operatorCat); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if operatorCat == nil || *operatorCat != ClassificationCategoryGPU {
			t.Errorf("operator_category = %v, want %q", operatorCat, ClassificationCategoryGPU)
		}
	})

	t.Run("an advance with no category writes no row at all", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})

		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}

		m := newCaptureCorrectionsTestModule(t, pool, true)
		overrides := []*results.ScreentestOverride{{ID: 1, ResultID: &resultID}}
		m.captureCorrectionsAfterOverride(t.Context(), overrides, results.OverrideCategoryTransientFailure, "", "alice")

		// A row with no label never reaches the few-shot read, and creating one
		// would snapshot an original_category the operator never disagreed with.
		// The conflict clause heals a NULL, but only when a later write lands;
		// nothing revisits a row corrected once, so not writing it is the fix.
		//
		// The count does not prove the guard by itself: the column CHECK rejects an
		// empty category too, so without it the write is attempted and swallowed.
		// What the guard buys is not attempting it on an ordinary advance.
		var rows int
		if err := pool.QueryRow(t.Context(),
			`SELECT COUNT(*) FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": ids[0]}).Scan(&rows); err != nil {
			t.Fatalf("scan: %v", err)
		}
		if rows != 0 {
			t.Errorf("row count = %d, want 0 — an advance without a category is not a correction", rows)
		}
	})
}

// TestCorrectionAttributionAcrossWriters pins the interaction between the two
// writers that share CorrectionCaptureEnabled. Flipping that flag wakes the
// corrections endpoint and the override-capture path together, so both reach
// the same row — and only one of them carries an operator's category.
func TestCorrectionAttributionAcrossWriters(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)

	resultIDFor := func(t *testing.T, failureID int64) int64 {
		t.Helper()
		var resultID int64
		if err := pool.QueryRow(t.Context(),
			`SELECT result_id FROM screentest_test_failures WHERE id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&resultID); err != nil {
			t.Fatalf("recover result_id: %v", err)
		}
		return resultID
	}
	type row struct {
		operatorCategory   *string
		correctedBy        string
		correctedAt        time.Time
		mappedFromOverride *string
	}
	readRow := func(t *testing.T, failureID int64) row {
		t.Helper()
		var r row
		if err := pool.QueryRow(t.Context(),
			`SELECT operator_category, corrected_by, corrected_at, mapped_from_override_category
			   FROM screentest_classification_corrections WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}).Scan(&r.operatorCategory, &r.correctedBy, &r.correctedAt, &r.mappedFromOverride); err != nil {
			t.Fatalf("read correction: %v", err)
		}
		return r
	}
	// Ages a seeded row so a later write has to move corrected_at by an hour to
	// pass, rather than by the microseconds between two NOW() reads.
	backdate := func(t *testing.T, failureID int64) {
		t.Helper()
		if _, err := pool.Exec(t.Context(),
			`UPDATE screentest_classification_corrections
			    SET corrected_at = NOW() - INTERVAL '1 hour'
			  WHERE failure_id = @id`,
			pgx.NamedArgs{"id": failureID}); err != nil {
			t.Fatalf("backdate correction: %v", err)
		}
	}

	t.Run("an advance-only override leaves an existing correction untouched", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		store := NewFailureClassificationStore(pool)

		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
			FailureID:        ids[0],
			OperatorCategory: ClassificationCategoryGPU,
			CorrectedBy:      "bob",
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("seed correction: %v", err)
		}
		backdate(t, ids[0])
		before := readRow(t, ids[0])

		// Alice advances the node without touching the category picker, so her
		// write is not a correction and must not reach the row at all.
		m := newCaptureCorrectionsTestModule(t, pool, true)
		resultID := resultIDFor(t, ids[0])
		m.captureCorrectionsAfterOverride(t.Context(),
			[]*results.ScreentestOverride{{ID: 1, ResultID: &resultID}},
			results.OverrideCategoryTransientFailure, "", "alice")

		after := readRow(t, ids[0])
		if after.operatorCategory == nil || *after.operatorCategory != ClassificationCategoryGPU {
			t.Errorf("operator_category = %v, want %q preserved", after.operatorCategory, ClassificationCategoryGPU)
		}
		if after.correctedBy != "bob" {
			t.Errorf("corrected_by = %q, want bob — alice chose no category", after.correctedBy)
		}
		if !after.correctedAt.Equal(before.correctedAt) {
			t.Errorf("corrected_at moved from %v to %v", before.correctedAt, after.correctedAt)
		}
		if after.mappedFromOverride != nil {
			t.Errorf("mapped_from_override_category = %q, want unset — alice's write should not have landed", *after.mappedFromOverride)
		}

		// Everything above is a no-change assertion and the write is best-effort,
		// so it would pass just as well if this module could never write. Prove it
		// can: the same call carrying a label does reach the row.
		m.captureCorrectionsAfterOverride(t.Context(),
			[]*results.ScreentestOverride{{ID: 2, ResultID: &resultID}},
			results.OverrideCategoryTransientFailure, ClassificationCategoryNetwork, "alice")
		if control := readRow(t, ids[0]); control.correctedBy != "alice" {
			t.Fatalf("corrected_by = %q after a labelled override, want alice — the write path is dead, so nothing above was proven", control.correctedBy)
		}
	})

	t.Run("an override that carries a category does take attribution", func(t *testing.T) {
		truncateClassificationTables(t, t.Context(), pool)
		_, ids := seedFailuresWithStates(t, t.Context(), pool, []string{""})
		store := NewFailureClassificationStore(pool)

		if err := store.UpsertCorrections(t.Context(), []UpsertCorrectionArgs{{
			FailureID:        ids[0],
			OperatorCategory: ClassificationCategoryNetwork,
			CorrectedBy:      "bob",
			Source:           correctionSourceDirect,
		}}); err != nil {
			t.Fatalf("seed correction: %v", err)
		}

		backdate(t, ids[0])
		before := readRow(t, ids[0])

		m := newCaptureCorrectionsTestModule(t, pool, true)
		resultID := resultIDFor(t, ids[0])
		m.captureCorrectionsAfterOverride(t.Context(),
			[]*results.ScreentestOverride{{ID: 1, ResultID: &resultID}},
			results.OverrideCategoryTransientFailure, ClassificationCategoryGPU, "alice")

		after := readRow(t, ids[0])
		if after.operatorCategory == nil || *after.operatorCategory != ClassificationCategoryGPU {
			t.Errorf("operator_category = %v, want %q", after.operatorCategory, ClassificationCategoryGPU)
		}
		if !after.correctedAt.After(before.correctedAt) {
			t.Errorf("corrected_at did not advance on a labelled overwrite: before=%v after=%v",
				before.correctedAt, after.correctedAt)
		}
		if after.correctedBy != "alice" {
			t.Errorf("corrected_by = %q, want alice — she supplied the category", after.correctedBy)
		}
	})
}

// newCaptureCorrectionsTestModule constructs the minimum *Module surface
// captureCorrectionsAfterOverride exercises: logger, config, resultsStore
// (real results.Store backed by the dbtest pool), and classificationStore.
func newCaptureCorrectionsTestModule(t *testing.T, pool *pgxpool.Pool, captureEnabled bool) *Module {
	t.Helper()
	return &Module{
		logger:              slogt.New(t),
		config:              &ModuleConfig{CorrectionCaptureEnabled: captureEnabled},
		resultsStore:        results.NewStore(pool, nil),
		classificationStore: NewFailureClassificationStore(pool),
	}
}

// TestHandleCreateOverrides_InvalidOperatorCategory proves the operator_category
// 400 guard fires. The guard runs before any store access, so a bad value is
// rejected without a DB or configured Module — and if it were removed, the
// invalid value would reach the DB CHECK, get swallowed by the best-effort
// correction loop, and the override would still return 201 with zero
// corrections written (a silent data-drop with no failing test).
func TestHandleCreateOverrides_InvalidOperatorCategory(t *testing.T) {
	m := &Module{}
	body := `{"result_ids":[1],"override_category":"` + results.OverrideCategoryTransientFailure +
		`","override_reason":"flaky","operator_category":"NOTACATEGORY"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/screen-test/overrides", strings.NewReader(body))
	w := httptest.NewRecorder()

	m.handleCreateOverrides(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (invalid operator_category must be rejected)", w.Code, http.StatusBadRequest)
	}
	if !strings.Contains(w.Body.String(), "invalid operator_category") {
		t.Errorf("body = %q, want it to name invalid operator_category", strings.TrimSpace(w.Body.String()))
	}
}
