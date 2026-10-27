// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func newCorrectionsTestModule(t *testing.T, pool *pgxpool.Pool, captureEnabled bool) *Module {
	t.Helper()
	return &Module{
		config:              &ModuleConfig{CorrectionCaptureEnabled: captureEnabled},
		logger:              slogt.New(t),
		classificationStore: NewFailureClassificationStore(pool),
	}
}

func postCorrection(t *testing.T, m *Module, ctx context.Context, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/screen-test/classification-corrections", bytes.NewReader([]byte(body)))
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	m.handleCreateClassificationCorrections(rec, req)
	return rec
}

func readCorrectionErrorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode correction error: %v; body=%q", err, rec.Body.String())
	}
	return body.Error
}

func readCorrectionRow(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, failureID int64) (operator string, original *string) {
	t.Helper()
	var op *string
	if err := pool.QueryRow(t.Context(), `
		SELECT operator_category, original_category
		  FROM screentest_classification_corrections
		 WHERE tenant_uuid = @t AND failure_id = @f`,
		pgx.NamedArgs{"t": tenant, "f": failureID}).Scan(&op, &original); err != nil {
		t.Fatalf("read correction row: %v", err)
	}
	if op != nil {
		operator = *op
	}
	return operator, original
}

func countCorrectionRows(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, failureID int64) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `
		SELECT COUNT(*) FROM screentest_classification_corrections
		 WHERE tenant_uuid = @t AND failure_id = @f`,
		pgx.NamedArgs{"t": tenant, "f": failureID}).Scan(&n); err != nil {
		t.Fatalf("count correction rows: %v", err)
	}
	return n
}

func readResultStatus(t *testing.T, pool *pgxpool.Pool, tenant uuid.UUID, resultID int64) string {
	t.Helper()
	var status string
	if err := pool.QueryRow(t.Context(), `
		SELECT status FROM screentest_run_results
		 WHERE tenant_uuid = @t AND id = @r`,
		pgx.NamedArgs{"t": tenant, "r": resultID}).Scan(&status); err != nil {
		t.Fatalf("read result status: %v", err)
	}
	return status
}

func seedClassifiedFailure(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenant uuid.UUID, runID, category string) seededFailure {
	t.Helper()
	seed := seedFailureForTenant(t, pool, tenant, runID)
	if err := NewFailureClassificationStore(pool).WriteRegexClassification(ctx, WriteRegexClassificationArgs{
		FailureID: seed.failureID, Category: category, Severity: "high",
		NormalizedReason: "n", LikelyRootCause: "r", Confidence: 0.85,
	}); err != nil {
		t.Fatalf("seed classification: %v", err)
	}
	return seed
}

func TestHandleCreateClassificationCorrections(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	tenant := uuid.New()
	anonCtx := ctxForTenant(t, tenant)
	ctx := token.ContextWithClaims(anonCtx, &token.Claims{Email: "op@example.com"})

	t.Run("disabled returns 409 and writes nothing", func(t *testing.T) {
		m := newCorrectionsTestModule(t, pool, false)
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "disabled-run", "network")
		rec := postCorrection(t, m, ctx, fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"NETWORK"}`, seed.failureID))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
		if code := readCorrectionErrorCode(t, rec); code != correctionErrCodeCaptureDisabled {
			t.Errorf("error = %q, want %q", code, correctionErrCodeCaptureDisabled)
		}
		if n := countCorrectionRows(t, pool, tenant, seed.failureID); n != 0 {
			t.Errorf("correction rows = %d, want 0 (gated off)", n)
		}
	})

	m := newCorrectionsTestModule(t, pool, true)

	t.Run("empty failure_ids returns 400", func(t *testing.T) {
		if rec := postCorrection(t, m, ctx, `{"failure_ids":[],"operator_category":"GPU"}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("invalid operator_category returns 400 and never coerces", func(t *testing.T) {
		// A real failure ID, so only the category check can reject this.
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "coerce-run", "network")
		// Lowercase is off the canonical taxonomy — must be rejected, not coerced.
		rec := postCorrection(t, m, ctx, fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"gpu"}`, seed.failureID))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "invalid operator_category") {
			t.Errorf("body = %q, want the operator_category rejection", rec.Body.String())
		}
		if n := countCorrectionRows(t, pool, tenant, seed.failureID); n != 0 {
			t.Errorf("rows = %d, want 0 (nothing coerced through)", n)
		}
	})

	t.Run("confirm records the operator label and the classifier baseline", func(t *testing.T) {
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "confirm-run", "network")
		rec := postCorrection(t, m, ctx, fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"NETWORK","expect_operator_category":""}`, seed.failureID))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}
		op, orig := readCorrectionRow(t, pool, tenant, seed.failureID)
		if op != "NETWORK" {
			t.Errorf("operator_category = %q, want NETWORK", op)
		}
		// An authenticated request must record its author.
		var correctedBy string
		if err := pool.QueryRow(t.Context(), `
			SELECT corrected_by FROM screentest_classification_corrections
			 WHERE tenant_uuid = @t AND failure_id = @f`,
			pgx.NamedArgs{"t": tenant, "f": seed.failureID}).Scan(&correctedBy); err != nil {
			t.Fatalf("read corrected_by: %v", err)
		}
		if correctedBy == "" {
			t.Error("corrected_by is empty; operator attribution was lost")
		}
		// The write boundary stores the seed's category uppercase.
		if orig == nil || *orig != ClassificationCategoryNetwork {
			t.Errorf("original_category = %v, want %v", orig, ClassificationCategoryNetwork)
		}
	})

	t.Run("confirm rejects an already labeled row without changing it", func(t *testing.T) {
		var logBuf bytes.Buffer
		staleModule := newCorrectionsTestModule(t, pool, true)
		staleModule.logger = slogt.New(t, slogt.Factory(func(w io.Writer) slog.Handler {
			return slog.NewJSONHandler(io.MultiWriter(w, &logBuf), nil)
		}))
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "stale-confirm-run", "network")
		if err := NewFailureClassificationStore(pool).UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:                  seed.failureID,
			OperatorCategory:           ClassificationCategorySoftware,
			OriginalCategory:           ptr("network"),
			MappedFromOverrideCategory: results.OverrideCategoryTransientFailure,
			CorrectedBy:                "first-operator",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("seed existing correction: %v", err)
		}
		var beforeCorrectedAt string
		if err := pool.QueryRow(t.Context(), `
			SELECT corrected_at::text
			  FROM screentest_classification_corrections
			 WHERE tenant_uuid = @t AND failure_id = @f`,
			pgx.NamedArgs{"t": tenant, "f": seed.failureID}).Scan(&beforeCorrectedAt); err != nil {
			t.Fatalf("read existing corrected_at: %v", err)
		}

		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"NETWORK","expect_operator_category":""}`, seed.failureID)
		rec := postCorrection(t, staleModule, ctx, body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
		}
		if code := readCorrectionErrorCode(t, rec); code != correctionErrCodeStaleConflict {
			t.Errorf("error = %q, want %q", code, correctionErrCodeStaleConflict)
		}
		var logRecord struct {
			Level      string  `json:"level"`
			Message    string  `json:"msg"`
			FailureIDs []int64 `json:"failure_ids"`
		}
		if err := json.NewDecoder(&logBuf).Decode(&logRecord); err != nil {
			t.Fatalf("decode stale correction log: %v", err)
		}
		if logRecord.Level != slog.LevelInfo.String() {
			t.Errorf("log level = %q, want %q", logRecord.Level, slog.LevelInfo)
		}
		if logRecord.Message != "classification correction: stale write rejected" {
			t.Errorf("log message = %q, want stale write rejection", logRecord.Message)
		}
		if len(logRecord.FailureIDs) != 1 || logRecord.FailureIDs[0] != seed.failureID {
			t.Errorf("logged failure_ids = %v, want [%d]", logRecord.FailureIDs, seed.failureID)
		}

		var operator, original, mapped, correctedBy, correctedAt string
		if err := pool.QueryRow(t.Context(), `
			SELECT operator_category, original_category, mapped_from_override_category,
			       corrected_by, corrected_at::text
			  FROM screentest_classification_corrections
			 WHERE tenant_uuid = @t AND failure_id = @f`,
			pgx.NamedArgs{"t": tenant, "f": seed.failureID}).Scan(
			&operator, &original, &mapped, &correctedBy, &correctedAt); err != nil {
			t.Fatalf("read correction after stale Confirm: %v", err)
		}
		if operator != ClassificationCategorySoftware {
			t.Errorf("operator_category = %q, want existing human label %q", operator, ClassificationCategorySoftware)
		}
		if original != ClassificationCategoryNetwork {
			t.Errorf("original_category = %q, want %q", original, ClassificationCategoryNetwork)
		}
		if mapped != results.OverrideCategoryTransientFailure {
			t.Errorf("mapped_from_override_category = %q, want %q", mapped, results.OverrideCategoryTransientFailure)
		}
		if correctedBy != "first-operator" {
			t.Errorf("corrected_by = %q, want first-operator", correctedBy)
		}
		if correctedAt != beforeCorrectedAt {
			t.Errorf("corrected_at = %q, want unchanged %q", correctedAt, beforeCorrectedAt)
		}
	})

	t.Run("non-empty operator category expectation returns 400", func(t *testing.T) {
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "invalid-expectation-run", "network")
		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"NETWORK","expect_operator_category":"GPU"}`, seed.failureID)
		rec := postCorrection(t, m, ctx, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
		if n := countCorrectionRows(t, pool, tenant, seed.failureID); n != 0 {
			t.Errorf("correction rows = %d, want 0", n)
		}
	})

	t.Run("re-correcting moves the label, preserves original_category, leaves status untouched", func(t *testing.T) {
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "edit-run", "network")
		first := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"SOFTWARE"}`, seed.failureID)
		if rec := postCorrection(t, m, ctx, first); rec.Code != http.StatusNoContent {
			t.Fatalf("first submit status = %d, want 204", rec.Code)
		}
		// Deliberately a different label the second time: the operator category
		// must move, while original_category keeps the classifier's first answer.
		second := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"MEMORY"}`, seed.failureID)
		if rec := postCorrection(t, m, ctx, second); rec.Code != http.StatusNoContent {
			t.Fatalf("second submit status = %d, want 204", rec.Code)
		}
		if n := countCorrectionRows(t, pool, tenant, seed.failureID); n != 1 {
			t.Errorf("correction rows = %d, want 1 (idempotent upsert)", n)
		}
		op, orig := readCorrectionRow(t, pool, tenant, seed.failureID)
		if op != "MEMORY" {
			t.Errorf("operator_category = %q, want MEMORY", op)
		}
		if orig == nil || *orig != ClassificationCategoryNetwork {
			t.Errorf("original_category = %v, want %v preserved from the first write", orig, ClassificationCategoryNetwork)
		}
		if status := readResultStatus(t, pool, tenant, seed.resultID); status != results.StatusFailed {
			t.Errorf("result status = %q, want unchanged %q", status, results.StatusFailed)
		}
	})

	t.Run("batch of multiple ids all recorded", func(t *testing.T) {
		s1 := seedClassifiedFailure(t, pool, ctx, tenant, "batch-run-1", "network")
		s2 := seedClassifiedFailure(t, pool, ctx, tenant, "batch-run-2", "gpu")
		body := fmt.Sprintf(`{"failure_ids":[%d,%d],"operator_category":"GPU"}`, s1.failureID, s2.failureID)
		if rec := postCorrection(t, m, ctx, body); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}
		if op, _ := readCorrectionRow(t, pool, tenant, s1.failureID); op != "GPU" {
			t.Errorf("failure 1 operator_category = %q, want GPU", op)
		}
		if op, _ := readCorrectionRow(t, pool, tenant, s2.failureID); op != "GPU" {
			t.Errorf("failure 2 operator_category = %q, want GPU", op)
		}
	})

	t.Run("batch exceeding MaxBatchSize returns 400", func(t *testing.T) {
		ids := make([]string, results.MaxBatchSize+1)
		for i := range ids {
			ids[i] = strconv.Itoa(i + 1) // distinct: asserts the cap, not dedup
		}
		body := `{"failure_ids":[` + strings.Join(ids, ",") + `],"operator_category":"GPU"}`
		rec := postCorrection(t, m, ctx, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "cannot exceed") {
			t.Errorf("body = %q, want the batch-size rejection", rec.Body.String())
		}
	})

	t.Run("non-positive failure_id returns 400", func(t *testing.T) {
		for _, id := range []string{"0", "-5"} {
			rec := postCorrection(t, m, ctx, `{"failure_ids":[`+id+`],"operator_category":"GPU"}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("id %s: status = %d, want 400", id, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "must be positive") {
				t.Errorf("id %s: body = %q, want the positivity rejection", id, rec.Body.String())
			}
		}
	})

	t.Run("unknown failure_id is rejected up front and the whole batch writes nothing", func(t *testing.T) {
		valid := seedClassifiedFailure(t, pool, ctx, tenant, "atomic-run", "network")
		const bogusID = int64(2000000001) // no such failure for this tenant
		body := fmt.Sprintf(`{"failure_ids":[%d,%d],"operator_category":"SOFTWARE"}`, valid.failureID, bogusID)
		if rec := postCorrection(t, m, ctx, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
		}
		// Validation happens before any write, so the valid ID in the same batch
		// is never committed either.
		if n := countCorrectionRows(t, pool, tenant, valid.failureID); n != 0 {
			t.Errorf("valid id rows = %d, want 0 (rejected before the write)", n)
		}
	})

	t.Run("duplicate failure_ids are deduplicated before the size cap", func(t *testing.T) {
		a := seedClassifiedFailure(t, pool, ctx, tenant, "dedup-run-a", "network")
		b := seedClassifiedFailure(t, pool, ctx, tenant, "dedup-run-b", "gpu")
		// More entries than the cap allows, but only two distinct IDs: this is
		// rejected as oversized unless duplicates are collapsed first.
		ids := make([]string, results.MaxBatchSize+1)
		for i := range ids {
			if i%2 == 0 {
				ids[i] = strconv.FormatInt(a.failureID, 10)
			} else {
				ids[i] = strconv.FormatInt(b.failureID, 10)
			}
		}
		body := `{"failure_ids":[` + strings.Join(ids, ",") + `],"operator_category":"GPU"}`
		if rec := postCorrection(t, m, ctx, body); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}
		if n := countCorrectionRows(t, pool, tenant, a.failureID); n != 1 {
			t.Errorf("rows for a = %d, want 1", n)
		}
		if n := countCorrectionRows(t, pool, tenant, b.failureID); n != 1 {
			t.Errorf("rows for b = %d, want 1", n)
		}
		for _, seeded := range []seededFailure{a, b} {
			events := queryCorrectionHistory(t, t.Context(), pool, tenant, seeded.failureID)
			if len(events) != 1 || events[0].Source != correctionSourceDirect ||
				events[0].OperatorCategory != ClassificationCategoryGPU ||
				events[0].MappedFromOverrideCategory != nil {
				t.Errorf("history for failure %d = %+v, want one direct GPU event with no disposition", seeded.failureID, events)
			}
		}
	})

	t.Run("a batch counts one correction per row but one latency sample", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
		metrics, err := initMetrics(meter, "test-dc")
		if err != nil {
			t.Fatalf("initMetrics: %v", err)
		}
		mm := newCorrectionsTestModule(t, pool, true)
		mm.metrics = metrics

		a := seedClassifiedFailure(t, pool, ctx, tenant, "metrics-run-a", "network")
		b := seedClassifiedFailure(t, pool, ctx, tenant, "metrics-run-b", "gpu")
		body := fmt.Sprintf(`{"failure_ids":[%d,%d],"operator_category":"GPU"}`, a.failureID, b.failureID)
		if rec := postCorrection(t, mm, ctx, body); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &rm); err != nil {
			t.Fatalf("collect: %v", err)
		}
		var written int64
		var samples uint64
		for _, sm := range rm.ScopeMetrics {
			for _, md := range sm.Metrics {
				switch md.Name {
				case MetricCorrectionsWritten:
					if sum, ok := md.Data.(metricdata.Sum[int64]); ok {
						for _, dp := range sum.DataPoints {
							written += dp.Value
						}
					}
				case MetricCorrectionWriteDuration:
					if h, ok := md.Data.(metricdata.Histogram[float64]); ok {
						for _, dp := range h.DataPoints {
							samples += dp.Count
						}
					}
				}
			}
		}
		if written != 2 {
			t.Errorf("corrections written = %d, want 2 (one per row)", written)
		}
		// The histogram measures one write call; a two-row batch must not emit two.
		if samples != 1 {
			t.Errorf("latency samples = %d, want 1 (one per batch)", samples)
		}
	})

	t.Run("correcting after an override preserves the override audit trail", func(t *testing.T) {
		seed := seedClassifiedFailure(t, pool, ctx, tenant, "override-then-edit", "network")
		// An override that carried a category records the disposition it came with.
		if err := NewFailureClassificationStore(pool).UpsertCorrections(ctx, []UpsertCorrectionArgs{{
			FailureID:                  seed.failureID,
			OperatorCategory:           ClassificationCategoryNetwork,
			OriginalCategory:           ptr("network"),
			MappedFromOverrideCategory: "transient_failure",
			CorrectedBy:                "operator",
			Source:                     correctionSourceOverride,
		}}); err != nil {
			t.Fatalf("seed override-sourced correction: %v", err)
		}
		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"GPU"}`, seed.failureID)
		if rec := postCorrection(t, m, ctx, body); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}
		// This endpoint has no override behind it, so it must not blank the column.
		var mapped *string
		if err := pool.QueryRow(t.Context(), `
			SELECT mapped_from_override_category
			  FROM screentest_classification_corrections
			 WHERE tenant_uuid = @t AND failure_id = @f`,
			pgx.NamedArgs{"t": tenant, "f": seed.failureID}).Scan(&mapped); err != nil {
			t.Fatalf("read mapped_from_override_category: %v", err)
		}
		if mapped == nil || *mapped != "transient_failure" {
			t.Errorf("mapped_from_override_category = %v, want transient_failure preserved", mapped)
		}
		if op, _ := readCorrectionRow(t, pool, tenant, seed.failureID); op != "GPU" {
			t.Errorf("operator_category = %q, want GPU", op)
		}
	})

	t.Run("another tenant's failure_id is rejected and writes nothing", func(t *testing.T) {
		otherTenant := uuid.New()
		otherSeed := seedClassifiedFailure(t, pool, ctxForTenant(t, otherTenant), otherTenant, "cross-tenant-run", "gpu")
		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"GPU","expect_operator_category":""}`, otherSeed.failureID)
		if rec := postCorrection(t, m, ctx, body); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (foreign failure_id looks absent); body=%s", rec.Code, rec.Body.String())
		}
		if n := countCorrectionRows(t, pool, otherTenant, otherSeed.failureID); n != 0 {
			t.Errorf("other-tenant rows = %d, want 0", n)
		}
		if n := countCorrectionRows(t, pool, tenant, otherSeed.failureID); n != 0 {
			t.Errorf("caller-tenant rows = %d, want 0", n)
		}
	})

	t.Run("a request without a user identity records an unknown author", func(t *testing.T) {
		m := newCorrectionsTestModule(t, pool, true)
		seed := seedClassifiedFailure(t, pool, anonCtx, tenant, "anon-run", "network")
		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"GPU"}`, seed.failureID)
		if rec := postCorrection(t, m, anonCtx, body); rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204; body=%s", rec.Code, rec.Body.String())
		}
		// The label is ground truth with or without an author; NULL keeps the
		// unknown out of distinct-author agreement counting.
		var correctedBy *string
		if err := pool.QueryRow(t.Context(), `
			SELECT corrected_by FROM screentest_classification_corrections
			 WHERE tenant_uuid = @t AND failure_id = @f`,
			pgx.NamedArgs{"t": tenant, "f": seed.failureID}).Scan(&correctedBy); err != nil {
			t.Fatalf("read corrected_by: %v", err)
		}
		if correctedBy != nil {
			t.Errorf("corrected_by = %q, want NULL", *correctedBy)
		}
		events := queryCorrectionHistory(t, t.Context(), pool, tenant, seed.failureID)
		if len(events) != 1 || events[0].CorrectedBy != "" || events[0].Source != correctionSourceDirect {
			t.Errorf("history = %+v, want one direct event with an unknown author", events)
		}
	})

	t.Run("a history-arm failure returns 500 and leaves both tables empty", func(t *testing.T) {
		// The test module has no metrics; without a reader the counter stays 0.
		reader := sdkmetric.NewManualReader()
		meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
		metrics, err := initMetrics(meter, "test-dc")
		if err != nil {
			t.Fatalf("initMetrics: %v", err)
		}
		mm := newCorrectionsTestModule(t, pool, true)
		mm.metrics = metrics

		seed := seedClassifiedFailure(t, pool, ctx, tenant, "fault-500-run", "network")
		installHistoryInsertFault(t, pool, seed.failureID)

		body := fmt.Sprintf(`{"failure_ids":[%d],"operator_category":"GPU"}`, seed.failureID)
		if rec := postCorrection(t, mm, ctx, body); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", rec.Code, rec.Body.String())
		}
		if n := countCorrectionRows(t, pool, tenant, seed.failureID); n != 0 {
			t.Errorf("projection rows = %d, want 0", n)
		}
		if events := queryCorrectionHistory(t, t.Context(), pool, tenant, seed.failureID); len(events) != 0 {
			t.Errorf("history events = %d, want 0", len(events))
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &rm); err != nil {
			t.Fatalf("collect: %v", err)
		}
		var upsertDirect int64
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
					if kind.AsString() == correctionErrorUpsert && src.AsString() == correctionSourceDirect {
						upsertDirect += dp.Value
					}
				}
			}
		}
		if upsertDirect != 1 {
			t.Errorf("upsert_error/direct = %d, want 1", upsertDirect)
		}
	})
}
