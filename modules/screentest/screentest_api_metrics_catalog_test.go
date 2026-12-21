// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

// metricCatalogStore stubs the one read apiMetricsCatalog performs. The
// embedded interface stays nil: any other call is a bug and should panic
// rather than silently return a zero value.
type metricCatalogStore struct {
	ResultsStoreProvider
	catalog map[string][]string
	err     error
}

func (s *metricCatalogStore) GetTestMetricMap(context.Context) (map[string][]string, error) {
	return s.catalog, s.err
}

func TestAPIMetricsCatalog(t *testing.T) {
	// Distinctive fragments of a driver-level failure; none may reach the client.
	const queryErrDetail = `relation "screentest_run_result_metrics" does not exist (SQLSTATE 42P01)`

	cases := []struct {
		name       string
		catalog    map[string][]string
		storeErr   error
		wantStatus int
		wantBody   string
	}{
		{
			// Test names go out sorted even though the literal below is not:
			// the store's ORDER BY dies in the map, and encoding/json's key
			// sorting is what the wire contract actually rests on.
			name: "catalog is returned verbatim",
			catalog: map[string][]string{
				"nccl_all_reduce": {"algbw", "busbw"},
				"gpu_burn":        {"temp_c"},
			},
			wantStatus: http.StatusOK,
			wantBody:   `{"test_metrics":{"gpu_burn":["temp_c"],"nccl_all_reduce":["algbw","busbw"]},"lookback_days":90}`,
		},
		{
			// The lookback literal is pinned rather than derived from the
			// constant: changing the window should break this and force a look
			// at the prose that describes it.
			name:       "no data serializes as an empty object",
			catalog:    map[string][]string{},
			wantStatus: http.StatusOK,
			wantBody:   `{"test_metrics":{},"lookback_days":90}`,
		},
		{
			name:       "query failure is a bare 500",
			storeErr:   errors.New("querying test metric map: " + queryErrDetail),
			wantStatus: http.StatusInternalServerError,
			wantBody:   "failed to query test metric catalog",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &Module{
				logger:       slogt.New(t),
				resultsStore: &metricCatalogStore{catalog: tc.catalog, err: tc.storeErr},
			}

			rec := httptest.NewRecorder()
			m.apiMetricsCatalog(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/catalog", nil))

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			// Compare the raw body rather than a decoded map: json.Unmarshal
			// folds a null test_metrics into an empty map and would hide the
			// regression this case exists to catch.
			if body := strings.TrimSpace(rec.Body.String()); body != tc.wantBody {
				t.Errorf("body = %q, want %q", body, tc.wantBody)
			}
			if tc.storeErr != nil {
				if strings.Contains(rec.Body.String(), queryErrDetail) {
					t.Errorf("response leaked the store error: %q", rec.Body.String())
				}
				return
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", got)
			}
		})
	}
}

// TestAPIMetricsCatalog_TenantScoped drives the real store so the tenant
// predicate is exercised end to end: the catalog a caller sees must never name
// another tenant's tests.
func TestAPIMetricsCatalog_TenantScoped(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	m := &Module{logger: slogt.New(t), resultsStore: results.NewStore(pool, nil)}

	seedMetric := func(t *testing.T, tenantUUID uuid.UUID, runID, testName, metricName string) {
		t.Helper()
		ctx := t.Context()
		var summaryID, resultID int64
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_run_summaries
			  (tenant_uuid, run_id, test_timestamp, schema_version, test_type, result_path, overall_passed)
			VALUES (@tenant_uuid, @run_id, NOW(), '1.0.1', 'SNST', 's3://test/r.json', TRUE)
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID}).Scan(&summaryID); err != nil {
			t.Fatalf("seed summary: %v", err)
		}
		if err := pool.QueryRow(ctx, `
			INSERT INTO screentest_run_results (tenant_uuid, summary_id, test_name, artifact_path, status)
			VALUES (@tenant_uuid, @summary_id, @test_name, '', 'PASSED')
			RETURNING id`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "summary_id": summaryID, "test_name": testName}).Scan(&resultID); err != nil {
			t.Fatalf("seed result: %v", err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO screentest_run_result_metrics
			  (tenant_uuid, summary_id, result_id, hostname, metric_name, value_text, value_numeric, value_type, unit)
			VALUES (@tenant_uuid, @summary_id, @result_id, NULL, @metric_name, '1', 1, 'number', 'GB/s')`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"summary_id":  summaryID,
				"result_id":   resultID,
				"metric_name": metricName,
			}); err != nil {
			t.Fatalf("seed metric: %v", err)
		}
	}

	// Neither tenant is the default one, so a dropped tenant predicate surfaces
	// as a leak rather than as an empty catalog.
	tenantA, tenantB := uuid.New(), uuid.New()
	seedMetric(t, tenantA, "catalog-run-a", "alpha-test", "bandwidth")
	seedMetric(t, tenantB, "catalog-run-b", "beta-test", "latency")

	catalogFor := func(t *testing.T, tenantUUID uuid.UUID) map[string][]string {
		t.Helper()
		ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/catalog", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		m.apiMetricsCatalog(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
		}
		var resp metricsCatalogResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v (body=%q)", err, rec.Body.String())
		}
		return resp.TestMetrics
	}

	for _, tc := range []struct {
		name       string
		tenantUUID uuid.UUID
		wantTest   string
		wantMetric string
		otherTest  string
	}{
		{"tenantA", tenantA, "alpha-test", "bandwidth", "beta-test"},
		{"tenantB", tenantB, "beta-test", "latency", "alpha-test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := catalogFor(t, tc.tenantUUID)
			if _, leaked := got[tc.otherTest]; leaked {
				t.Errorf("catalog contains %q from the other tenant: %v", tc.otherTest, got)
			}
			metrics := got[tc.wantTest]
			if len(metrics) != 1 || metrics[0] != tc.wantMetric {
				t.Errorf("%s metrics = %v, want [%s]", tc.wantTest, metrics, tc.wantMetric)
			}
		})
	}
}

func TestMetricsCatalogRouteRequiresViewScope(t *testing.T) {
	mux := http.NewServeMux()
	authorizer := &thresholdOverrideRecordingAuthorizer{}
	module := &Module{logger: slogt.New(t)}
	module.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authorizer))

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/screen-test/metrics/catalog", nil))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusForbidden)
	}
	if len(authorizer.scopes) != 1 || authorizer.scopes[0] != ScopeScreentestView {
		t.Fatalf("authorized scopes = %v, want [%q]", authorizer.scopes, ScopeScreentestView)
	}
}
