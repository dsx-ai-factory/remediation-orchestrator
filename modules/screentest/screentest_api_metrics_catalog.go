// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
)

// metricsCatalogResponse is the body of GET /api/v1/screen-test/metrics/catalog.
type metricsCatalogResponse struct {
	TestMetrics map[string][]string `json:"test_metrics"`
	// LookbackDays travels with the map so callers read the window off the
	// response instead of hard-coding a number that drifts when the store's
	// window changes.
	LookbackDays int `json:"lookback_days"`
}

// apiMetricsCatalog exposes the test/metric name pairs that the metric data
// endpoint accepts, so callers do not have to read them off the UI.
//
// @Summary List the screen test metric catalog
// @Description Returns every test name with numeric metrics ingested inside the catalog lookback window, mapped to that test's metric names sorted alphabetically. The window is measured from when Remediation Orchestrator recorded a result, not from when the test ran, and lookback_days reports its length in days. Names are exact and case-sensitive: they are the values to pass as test_name and metric_name to /api/v1/screen-test/metrics/data. Results are scoped to the caller's tenant.
// @Tags screen-test
// @Produce json
// @Success 200 {object} metricsCatalogResponse
// @Failure 500 {string} string "Internal Server Error"
// @Router /api/v1/screen-test/metrics/catalog [get]
func (m *Module) apiMetricsCatalog(w http.ResponseWriter, r *http.Request) {
	catalog, err := m.MetricsCatalog(r.Context())
	if err != nil {
		httpresponse.WriteError(w, r, m.logger, err)
		return
	}
	m.writeJSON(w, r, catalog)
}

// TestMetricCatalog is the screen test metric catalog.
type TestMetricCatalog = metricsCatalogResponse

// MetricsCatalog returns the test names that have numeric metrics, with the
// metric names of each test. The errors are those of
// GET /api/v1/screen-test/metrics/catalog.
func (m *Module) MetricsCatalog(ctx context.Context) (TestMetricCatalog, error) {
	catalog, err := m.resultsStore.GetTestMetricMap(ctx)
	if err != nil {
		m.logger.Error("failed to query test metric catalog", "error", err)
		return TestMetricCatalog{}, internalError("failed to query test metric catalog")
	}
	return TestMetricCatalog{
		TestMetrics:  catalog,
		LookbackDays: results.TestMetricCatalogLookbackDays,
	}, nil
}
