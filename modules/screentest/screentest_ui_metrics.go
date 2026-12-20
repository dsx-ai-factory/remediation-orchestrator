// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/httpresponse"
)

// MaxNodeFilterHosts and MaxNodeFilterRegexLen are the node_filter limits of
// GET /api/v1/screen-test/metrics/data.
const (
	MaxNodeFilterHosts    = 10_000
	MaxNodeFilterRegexLen = 200
)

func (m *Module) handleMetricExplorer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	testMetricMap, err := m.resultsStore.GetTestMetricMap(ctx)
	if err != nil {
		m.logger.Error("failed to get test metric map", "error", err)
		htmlutil.WriteInternalServerError(w, r, "failed to load test metrics")
		return
	}

	data := htmlutil.MapPage{
		"Title":         "Metric Explorer",
		"TestMetricMap": testMetricMap,
	}

	htmlutil.RenderTemplate(r.WithContext(ctx), templateFS, "templates/screen_test_metrics.html", w, data)
}

func (m *Module) apiMetricExplorerData(w http.ResponseWriter, r *http.Request) {
	result, err := m.MetricsData(r.Context(), r.URL.Query())
	if err != nil {
		httpresponse.WriteError(w, r, m.logger, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		m.logger.Error("failed to encode metric explorer response", "error", err)
	}
}

// MetricsData returns the values of one metric of one test in a time window.
// The query parameters and errors are those of
// GET /api/v1/screen-test/metrics/data.
func (m *Module) MetricsData(ctx context.Context, q url.Values) (*results.MetricTrendResult, error) {
	testName := q.Get("test_name")
	if testName == "" {
		return nil, badRequest(errors.New("test_name is required"))
	}

	metricName := q.Get("metric_name")
	if metricName == "" {
		return nil, badRequest(errors.New("metric_name is required"))
	}

	fromTime, err := parseTimeParam(q, "from")
	if err != nil {
		return nil, badRequest(errors.New("invalid or missing 'from' parameter"))
	}
	toTime, err := parseTimeParam(q, "to")
	if err != nil {
		return nil, badRequest(errors.New("invalid or missing 'to' parameter"))
	}

	opts := results.MetricTrendOptions{
		TestName:   testName,
		MetricName: metricName,
		From:       fromTime,
		To:         toTime,
	}

	if nodeFilter := q.Get("node_filter"); nodeFilter != "" {
		if strings.Contains(nodeFilter, "[") {
			seq, slurmErr := slurmutil.EnumerateNodeList(nodeFilter)
			if slurmErr != nil {
				return nil, badRequest(fmt.Errorf("invalid node filter: %v", slurmErr))
			}
			var hostnames []string
			for h := range seq {
				if len(hostnames) >= MaxNodeFilterHosts {
					return nil, badRequest(fmt.Errorf("node filter expands to more than %d nodes", MaxNodeFilterHosts))
				}
				hostnames = append(hostnames, h)
			}
			if len(hostnames) == 0 {
				return nil, badRequest(errors.New("node filter matched no hostnames"))
			}
			opts.ResolvedHostnames = hostnames
		} else {
			if len(nodeFilter) > MaxNodeFilterRegexLen {
				return nil, badRequest(fmt.Errorf("node filter regex must be %d characters or fewer", MaxNodeFilterRegexLen))
			}
			if _, regexErr := regexp.Compile(nodeFilter); regexErr != nil {
				return nil, badRequest(fmt.Errorf("invalid node filter regex: %v", regexErr))
			}
			opts.HostnameRegex = &nodeFilter
		}
	}

	if tagsParam := q.Get("tags"); tagsParam != "" {
		for _, tag := range strings.Split(tagsParam, ",") {
			tag = strings.TrimSpace(tag)
			if tag != "" {
				opts.Tags = append(opts.Tags, tag)
			}
		}
	}

	// Config filters are dedicated params (AND semantics), not merged into tags (OR).
	opts.HardwareConfig = strings.TrimSpace(q.Get("hw_config"))
	opts.SoftwareConfig = strings.TrimSpace(q.Get("sw_config"))

	result, err := m.resultsStore.GetMetricTrend(ctx, opts)
	if err != nil {
		if errors.Is(err, results.ErrInvalidInput) {
			m.logger.Error("invalid metric explorer input", "error", err)
			return nil, badRequest(errors.New("invalid input"))
		}
		m.logger.Error(fmt.Sprintf("failed to get metric explorer data for test %q and metric %q", testName, metricName), "error", err)
		return nil, internalError("failed to query metric data")
	}
	return result, nil
}

func parseTimeParam(q url.Values, name string) (time.Time, error) {
	s := q.Get(name)
	if s == "" {
		return time.Time{}, fmt.Errorf("%s is required", name)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid %s", name)
	}
	return t, nil
}

const (
	defaultOutlierLookbackDays = 90
	maxOutlierLookbackDays     = 365
)

// outlierResponse is the JSON envelope returned by handleGetOutliers. Truncated
// is true when the underlying query hit the row cap.
type outlierResponse struct {
	Outliers  []results.OutlierResult `json:"outliers"`
	Truncated bool                    `json:"truncated"`
}

// handleGetOutliers returns observations outside active dynamic thresholds within
// ?lookback_days=N (default 90, silently clamped to [1, 365]).
func (m *Module) handleGetOutliers(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	lookback := defaultOutlierLookbackDays
	if raw := q.Get("lookback_days"); raw != "" {
		parsed, parseErr := strconv.Atoi(raw)
		if parseErr != nil {
			http.Error(w, "invalid lookback_days", http.StatusBadRequest)
			return
		}
		if parsed <= 0 {
			http.Error(w, "lookback_days must be positive", http.StatusBadRequest)
			return
		}
		lookback = parsed
		if lookback > maxOutlierLookbackDays {
			lookback = maxOutlierLookbackDays
		}
	}

	outliers, truncated, err := m.resultsStore.GetOutliers(ctx, lookback)
	if err != nil {
		m.logger.Error("failed to query outliers", "lookback_days", lookback, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	resp := outlierResponse{Outliers: outliers, Truncated: truncated}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(resp); err != nil {
		m.logger.Error("failed to encode outliers response", "error", err)
	}
}

// thresholdResponse is the JSON envelope returned by handleGetThreshold.
// IsGlobal is true when the returned threshold is the global (NULL/NULL
// config) row rather than a per-config match.
type thresholdResponse struct {
	TestName       string    `json:"test_name"`
	MetricName     string    `json:"metric_name"`
	HardwareConfig *string   `json:"hardware_config"`
	SoftwareConfig *string   `json:"software_config"`
	ThresholdMin   *float64  `json:"threshold_min"`
	ThresholdMax   *float64  `json:"threshold_max"`
	Unit           *string   `json:"unit"`
	SampleCount    *int      `json:"sample_count"`
	SampleMean     *float64  `json:"sample_mean"`
	SampleStdDev   *float64  `json:"sample_stddev"`
	GeneratedAt    time.Time `json:"generated_at"`
	IsGlobal       bool      `json:"is_global"`
}

// handleGetThreshold returns the active threshold for ?test_name=X&metric_name=Y.
// Optional hw_config + sw_config params request a per-config match with
// global fallback; providing only one of the two is treated as a global
// lookup (a partial key cannot match a per-config row). A metric without an
// active threshold is a normal state, not an error: it returns 200 with an
// empty JSON object so browsers don't log a console error for the common
// case; clients detect absence by the missing threshold fields.
func (m *Module) handleGetThreshold(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()

	testName := strings.TrimSpace(q.Get("test_name"))
	metricName := strings.TrimSpace(q.Get("metric_name"))
	if testName == "" || metricName == "" {
		http.Error(w, "test_name and metric_name are required", http.StatusBadRequest)
		return
	}
	hwConfig := strings.TrimSpace(q.Get("hw_config"))
	swConfig := strings.TrimSpace(q.Get("sw_config"))

	th, err := m.resultsStore.GetThresholdForMetric(ctx, testName, metricName, hwConfig, swConfig)
	if err != nil {
		switch {
		case errors.Is(err, results.ErrThresholdNotFound):
			w.Header().Set("Content-Type", "application/json")
			if _, err = w.Write([]byte("{}")); err != nil {
				m.logger.Error("failed to write empty threshold response", "error", err)
			}
		case errors.Is(err, results.ErrInvalidInput):
			http.Error(w, "invalid input", http.StatusBadRequest)
		default:
			m.logger.Error("failed to query threshold",
				"test_name", testName, "metric_name", metricName, "error", err)
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}
		return
	}

	resp := thresholdResponse{
		TestName:       th.TestName,
		MetricName:     th.MetricName,
		HardwareConfig: th.HardwareConfig,
		SoftwareConfig: th.SoftwareConfig,
		ThresholdMin:   th.ThresholdMin,
		ThresholdMax:   th.ThresholdMax,
		Unit:           th.Unit,
		SampleCount:    th.SampleCount,
		SampleMean:     th.SampleMean,
		SampleStdDev:   th.SampleStdDev,
		GeneratedAt:    th.GeneratedAt,
		IsGlobal:       th.HardwareConfig == nil && th.SoftwareConfig == nil,
	}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(resp); err != nil {
		m.logger.Error("failed to encode threshold response", "error", err)
	}
}

// handleGetAvailableConfigs returns the distinct (hw_config, sw_config) pairs
// present in the tenant's run tags.
func (m *Module) handleGetAvailableConfigs(w http.ResponseWriter, r *http.Request) {
	pairs, err := m.resultsStore.GetAvailableConfigPairs(r.Context())
	if err != nil {
		m.logger.Error("failed to query available config pairs", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err = json.NewEncoder(w).Encode(pairs); err != nil {
		m.logger.Error("failed to encode available configs response", "error", err)
	}
}

const (
	// maxCompareConfigs caps the number of distinct (hw, sw) tuples the
	// compare endpoint accepts per request. 50 covers any realistic
	// comparison while bounding query parameter array size.
	maxCompareConfigs = 50
	// maxConfigSideLen mirrors the screentest_tags.value length cap
	// (128 chars). Values longer than this cannot match any row.
	maxConfigSideLen = 128
)

// handleMetricCompareData returns per-(test, metric, hw_config, sw_config)
// aggregates for the supplied (hw, sw) tuples. Each `config` query param is
// `hw:sw` with both sides non-empty. Requires at least 2 distinct tuples;
// dedup + sort happen here so the store receives a canonical input.
//
// Single-colon separator is safe because the screentest_tags_value_check
// schema constraint restricts tag values to [A-Za-z0-9_.-] (no colons in
// values); the stripped hw_config / sw_config values cannot contain colons,
// so the first colon unambiguously separates the two sides.
func (m *Module) handleMetricCompareData(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rawConfigs := r.URL.Query()["config"]

	seen := make(map[results.ConfigPair]struct{}, len(rawConfigs))
	configs := make([]results.ConfigPair, 0, len(rawConfigs))
	for _, raw := range rawConfigs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		hw, sw, ok := strings.Cut(raw, ":")
		if !ok {
			http.Error(w, "config must be in the form hw:sw", http.StatusBadRequest)
			return
		}
		hw = strings.TrimSpace(hw)
		sw = strings.TrimSpace(sw)
		if hw == "" || sw == "" {
			http.Error(w, "config requires non-empty hw and sw values", http.StatusBadRequest)
			return
		}
		if len(hw) > maxConfigSideLen || len(sw) > maxConfigSideLen {
			http.Error(w, fmt.Sprintf("config value must be %d characters or fewer per side", maxConfigSideLen), http.StatusBadRequest)
			return
		}
		pair := results.ConfigPair{HardwareConfig: hw, SoftwareConfig: sw}
		if _, ok := seen[pair]; ok {
			continue
		}
		seen[pair] = struct{}{}
		configs = append(configs, pair)
	}
	if len(configs) < 2 {
		http.Error(w, "comparison requires at least 2 configs", http.StatusBadRequest)
		return
	}
	if len(configs) > maxCompareConfigs {
		http.Error(w, fmt.Sprintf("comparison accepts at most %d distinct configs", maxCompareConfigs), http.StatusBadRequest)
		return
	}
	sort.Slice(configs, func(i, j int) bool {
		if configs[i].HardwareConfig != configs[j].HardwareConfig {
			return configs[i].HardwareConfig < configs[j].HardwareConfig
		}
		return configs[i].SoftwareConfig < configs[j].SoftwareConfig
	})

	aggregates, err := m.resultsStore.GetMetricAggregatesForConfigs(ctx, configs)
	if err != nil {
		m.logger.Error("failed to get metric aggregates for configs", "error", err, "configs", configs)
		http.Error(w, "failed to query metric aggregates", http.StatusInternalServerError)
		return
	}
	if aggregates == nil {
		aggregates = []results.MetricAggregate{}
	}

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(aggregates); err != nil {
		m.logger.Error("failed to encode metric compare response", "error", err)
	}
}
