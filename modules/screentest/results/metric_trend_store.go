// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type (
	// MetricTrendOptions selects which data GetMetricTrend returns.
	MetricTrendOptions struct {
		TestName   string
		MetricName string
		From       time.Time
		To         time.Time
		// ResolvedHostnames is set when the caller expanded a Slurm pattern into
		// a concrete node list. Mutually exclusive with HostnameRegex.
		ResolvedHostnames []string
		// HostnameRegex is set when the caller provided a plain regex string.
		HostnameRegex *string
		Tags          []string
		// HardwareConfig / SoftwareConfig scope the trend to runs carrying the
		// matching hw_config:/sw_config: tag. Set together they AND (a run must
		// carry both); each empty value is ignored. Distinct from Tags, which OR.
		HardwareConfig string
		SoftwareConfig string
	}

	// MetricTrendResult holds all chart data for one metric across the requested window.
	MetricTrendResult struct {
		Unit          string         `json:"unit"`
		Stats         MetricStats    `json:"stats"`
		ScatterPoints []ScatterPoint `json:"scatter_points"`
		TrendBuckets  []TrendBucket  `json:"trend_buckets"`
		HistBuckets   []HistBucket   `json:"hist_buckets"`
		BoxBuckets    []BoxBucket    `json:"box_buckets"`
	}

	// MetricStats holds global summary statistics for the full result set.
	MetricStats struct {
		Count  int     `json:"count"`
		Mean   float64 `json:"mean"`
		Median float64 `json:"median"`
		StdDev float64 `json:"std_dev"`
		P10    float64 `json:"p10"`
		P90    float64 `json:"p90"`
		Min    float64 `json:"min"`
		Max    float64 `json:"max"`
		// OutlierCount counts scatter points where ABS(value - mean) > outlierSigma*stddev,
		// including both per-host and test-level aggregate rows.
		OutlierCount int `json:"outlier_count"`
	}

	// ScatterPoint is one observation plotted as (timestamp, value).
	// Hostname is nil for test-level aggregate metrics (MRST/WLST never record per-host metrics).
	// RunID is always set; use Hostname == nil to distinguish test-level aggregate rows from
	// per-host rows.
	ScatterPoint struct {
		Hostname  *string   `json:"hostname" db:"hostname"`
		RunID     *string   `json:"run_id" db:"run_id"`
		Timestamp time.Time `json:"timestamp" db:"test_timestamp"`
		Value     float64   `json:"value" db:"value_numeric"`
		IsOutlier bool      `json:"is_outlier" db:"is_outlier"`
	}

	// TrendBucket holds time-bucketed aggregates for the trend overlay.
	TrendBucket struct {
		Bucket time.Time `json:"bucket" db:"bucket"`
		Median float64   `json:"median" db:"median"`
		P90    float64   `json:"p90" db:"p90"`
		Max    float64   `json:"max" db:"max"`
	}

	// HistBucket is one equal-width bin in the value distribution histogram.
	HistBucket struct {
		Low   float64 `json:"low"`
		High  float64 `json:"high"`
		Count int     `json:"count"`
	}

	// BoxBucket is one box-and-whisker entry per time bucket.
	// WMin and WMax are the non-outlier floor/ceiling (values within mean ± outlierSigma*σ);
	// the chart plugin renders outlier dots only for values outside [WMin, WMax].
	// Outliers is capped at maxOutliersPerBucket entries to bound response size.
	BoxBucket struct {
		Bucket            time.Time `json:"bucket" db:"bucket"`
		WMin              float64   `json:"w_min" db:"wmin"`
		Q1                float64   `json:"q1" db:"q1"`
		Median            float64   `json:"median" db:"median"`
		Q3                float64   `json:"q3" db:"q3"`
		WMax              float64   `json:"w_max" db:"wmax"`
		Outliers          []float64 `json:"outliers" db:"outliers"`
		Items             []float64 `json:"items" db:"items"`
		OutliersTruncated bool      `json:"outliers_truncated" db:"-"`
	}
)

const (
	histogramBuckets     = 20
	maxOutliersPerBucket = 100  // cap sent to the browser
	maxOutliersFromDB    = 1000 // cap pulled from PostgreSQL via array slice
	maxItemsPerBucket    = 200  // caps JSON payload; ~2 KB per bucket at 8 bytes/float64
	// outlierSigma is the number of standard deviations from the mean beyond
	// which a value is considered an outlier.
	outlierSigma = 2
	// TestMetricCatalogLookbackDays limits GetTestMetricMap to recently
	// ingested results. Exported so the catalog API can report the window its
	// response reflects rather than restating the number in prose that drifts
	// when this changes.
	TestMetricCatalogLookbackDays = 90
	DailyBucketMaxWindow          = 14 * 24 * time.Hour
)

// trendBucketUnit selects the DATE_TRUNC unit for the given window so that
// narrow windows produce fine-grained buckets and wide windows stay readable.
func trendBucketUnit(d time.Duration) string {
	if d <= DailyBucketMaxWindow {
		return "day"
	}
	return "week"
}

// runTagExists builds an EXISTS predicate over a summary row aliased `s`,
// selecting runs that carry a tag satisfying valueCond — matched either directly
// (srt.run_id = s.run_id) or through the orchestration phase/node-group bridge,
// since screentest_run_tag.run_id references the parent orchestration run while
// s.run_id is the child script workflow RunID for orchestrator-flow data.
// valueCond is a SQL boolean over the screentest_tags alias `st`, e.g.
// "st.value = ANY(@tags)" or "st.value = @hw_config_tag". Every table carries
// tenant_uuid, so the predicate stays scoped to the summary's tenant throughout.
func runTagExists(valueCond string) string {
	return `EXISTS (
			SELECT 1 FROM screentest_run_tag srt
			JOIN screentest_tags st ON srt.tag_id = st.id AND st.tenant_uuid = srt.tenant_uuid
			WHERE srt.tenant_uuid = s.tenant_uuid
			  AND ` + valueCond + `
			  AND (
			    srt.run_id = s.run_id
			    OR EXISTS (
			      SELECT 1
			      FROM screentest_node_group_runs ngr
			      JOIN screentest_phase_runs pr ON pr.id = ngr.phase_run_id AND pr.tenant_uuid = ngr.tenant_uuid
			      WHERE ngr.tenant_uuid = s.tenant_uuid
			        AND ngr.run_id = s.run_id
			        AND pr.screentest_run_id = srt.run_id
			    )
			  )
		)`
}

// buildMetricBaseCTE returns the "base AS (...)" fragment and the pgx.NamedArgs
// map for all queries. The base CTE emits one row per qualifying metric value.
//
// test_timestamp is on screentest_run_summaries (not screentest_run_results),
// so the base CTE always JOINs through screentest_run_summaries for time
// filtering and tag lookups.
func buildMetricBaseCTE(opts MetricTrendOptions, bucketUnit string, tenantUUID uuid.UUID) (string, pgx.NamedArgs, error) {
	args := pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"test_name":   opts.TestName,
		"metric_name": opts.MetricName,
		"from_time":   opts.From,
		"to_time":     opts.To,
	}

	hostnameFilter := ""
	if len(opts.ResolvedHostnames) > 0 {
		// Null-hostname rows are test-level aggregates; include them when the
		// run's node list contains a matching host.
		hostnameFilter = `AND (m.hostname = ANY(@hostnames) OR (m.hostname IS NULL AND EXISTS (
			SELECT 1 FROM screentest_run_results_nodes rn
			WHERE rn.result_id = m.result_id AND rn.tenant_uuid = m.tenant_uuid AND rn.hostname = ANY(@hostnames)
		)))`
		args["hostnames"] = opts.ResolvedHostnames
	} else if opts.HostnameRegex != nil {
		// Pre-validate with Go's RE2 engine to reject pathological patterns
		// that could cause ReDoS in PostgreSQL's POSIX regex engine.
		if _, err := regexp.Compile(*opts.HostnameRegex); err != nil {
			return "", nil, fmt.Errorf("%w: invalid hostname regex: %w", ErrInvalidInput, err)
		}
		hostnameFilter = `AND (m.hostname ~ @hostname_regex OR (m.hostname IS NULL AND EXISTS (
			SELECT 1 FROM screentest_run_results_nodes rn
			WHERE rn.result_id = m.result_id AND rn.tenant_uuid = m.tenant_uuid AND rn.hostname ~ @hostname_regex
		)))`
		args["hostname_regex"] = *opts.HostnameRegex
	}

	tagFilter := ""
	if len(opts.Tags) > 0 {
		tagFilter = "AND " + runTagExists("st.value = ANY(@tags)")
		args["tags"] = opts.Tags
	}

	// Config selections AND: a run must match the exact hw+sw the user picked
	// (a gb200/cuda-12.4 filter must not surface gb200/cuda-12.6 data). The
	// generic tags filter ORs — those are additive refinements, not an identity.
	configFilter := ""
	addConfigTag := func(param, prefix, value string) {
		if value == "" {
			return
		}
		args[param] = prefix + value
		configFilter += "\n\t\tAND " + runTagExists("st.value = @"+param)
	}
	addConfigTag("hw_config_tag", "hw_config:", opts.HardwareConfig)
	addConfigTag("sw_config_tag", "sw_config:", opts.SoftwareConfig)

	// DATE_TRUNC requires a string literal for the unit argument at parse time.
	// Guard against programmer error: only values from trendBucketUnit are valid.
	switch bucketUnit {
	case "day", "week":
	default:
		return "", nil, fmt.Errorf("buildMetricBaseCTE: invalid bucketUnit %q, supported values are 'day' and 'week'", bucketUnit)
	}
	cte := fmt.Sprintf(`base AS (
		SELECT
			m.hostname,
			s.run_id,
			s.test_timestamp,
			m.value_numeric,
			m.unit,
			DATE_TRUNC('%s', s.test_timestamp) AS bucket
		FROM screentest_run_result_metrics m
		JOIN screentest_run_results r ON r.id = m.result_id AND r.tenant_uuid = m.tenant_uuid
		JOIN screentest_run_summaries s ON s.id = r.summary_id AND s.tenant_uuid = r.tenant_uuid
		WHERE m.tenant_uuid = @tenant_uuid
		  AND r.test_name = @test_name
		  AND m.metric_name = @metric_name
		  AND s.test_timestamp BETWEEN @from_time AND @to_time
		  AND m.value_numeric IS NOT NULL
		  %s
		  %s
		  %s
	)`, bucketUnit, hostnameFilter, tagFilter, configFilter)

	return cte, args, nil
}

// testMetricRow is an intermediate type for collecting GetTestMetricMap results.
type testMetricRow struct {
	TestName string   `db:"test_name"`
	Metrics  []string `db:"metrics"`
}

// GetTestMetricMap returns a map of test_name → sorted metric names for tests
// that have at least one non-null numeric metric value. The map is never nil.
// The window is measured against created_at, so it bounds when a result was
// ingested rather than when the test ran.
func (s *Store) GetTestMetricMap(ctx context.Context) (map[string][]string, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT r.test_name, array_agg(DISTINCT m.metric_name ORDER BY m.metric_name) AS metrics
		FROM screentest_run_result_metrics m
		JOIN screentest_run_results r ON r.id = m.result_id AND r.tenant_uuid = m.tenant_uuid
		WHERE m.tenant_uuid = @tenant_uuid
		  AND m.value_numeric IS NOT NULL
		  AND r.created_at > NOW() - INTERVAL '%d days'
		GROUP BY r.test_name
		ORDER BY r.test_name ASC
	`, TestMetricCatalogLookbackDays), pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("querying test metric map: %w", err)
	}

	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[testMetricRow])
	if err != nil {
		return nil, fmt.Errorf("collecting test metric map: %w", err)
	}

	result := make(map[string][]string, len(collected))
	for _, r := range collected {
		result[r.TestName] = r.Metrics
	}
	return result, nil
}

// GetMetricTrend returns scatter, trend, histogram, box-plot, and summary
// statistics for one metric over the given window. Returns a zero-value result
// (no error) when no data matches the filter options.
func (s *Store) GetMetricTrend(ctx context.Context, opts MetricTrendOptions) (*MetricTrendResult, error) {
	if opts.TestName == "" {
		return nil, fmt.Errorf("%w: test name is required", ErrInvalidInput)
	}
	if opts.MetricName == "" {
		return nil, fmt.Errorf("%w: metric name is required", ErrInvalidInput)
	}
	if !opts.From.Before(opts.To) {
		return nil, fmt.Errorf("%w: from must be before to", ErrInvalidInput)
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	bucketUnit := trendBucketUnit(opts.To.Sub(opts.From))
	baseCTE, baseArgs, err := buildMetricBaseCTE(opts, bucketUnit, tenantUUID)
	if err != nil {
		return nil, err
	}

	stats, unit, err := s.queryMetricStats(ctx, baseCTE, baseArgs)
	if err != nil {
		return nil, err
	}
	if stats.Count == 0 {
		return &MetricTrendResult{}, nil
	}
	if math.IsNaN(stats.Mean) || math.IsInf(stats.Mean, 0) ||
		math.IsNaN(stats.StdDev) || math.IsInf(stats.StdDev, 0) {
		return nil, fmt.Errorf("metric stats contain non-finite values (mean=%v stddev=%v)", stats.Mean, stats.StdDev)
	}

	// Outlier detection uses global mean/stddev (not per-bucket) so that a value
	// is flagged relative to the overall dataset, not just its time window.
	scatter, err := s.queryScatter(ctx, baseCTE, baseArgs, stats.Mean, stats.StdDev)
	if err != nil {
		return nil, err
	}

	trend, err := s.queryTrend(ctx, baseCTE, baseArgs)
	if err != nil {
		return nil, err
	}

	hist, err := s.queryHistogram(ctx, baseCTE, baseArgs, stats)
	if err != nil {
		return nil, err
	}

	box, err := s.queryBoxPlot(ctx, baseCTE, baseArgs, stats.Mean, stats.StdDev)
	if err != nil {
		return nil, err
	}

	for _, p := range scatter {
		if p.IsOutlier {
			stats.OutlierCount++
		}
	}

	return &MetricTrendResult{
		Unit:          unit,
		Stats:         stats,
		ScatterPoints: scatter,
		TrendBuckets:  trend,
		HistBuckets:   hist,
		BoxBuckets:    box,
	}, nil
}

func (s *Store) queryMetricStats(ctx context.Context, baseCTE string, args pgx.NamedArgs) (MetricStats, string, error) {
	q := fmt.Sprintf(`WITH %s
		SELECT
			COUNT(*),
			COALESCE(AVG(value_numeric), 0),
			COALESCE(PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY value_numeric), 0),
			COALESCE(STDDEV_POP(value_numeric), 0),
			COALESCE(PERCENTILE_CONT(0.1) WITHIN GROUP (ORDER BY value_numeric), 0),
			COALESCE(PERCENTILE_CONT(0.9) WITHIN GROUP (ORDER BY value_numeric), 0),
			COALESCE(MIN(value_numeric), 0),
			COALESCE(MAX(value_numeric), 0),
			COALESCE(MAX(unit::text), '')
		FROM base`, baseCTE)

	var stats MetricStats
	var unit string
	err := s.pool.QueryRow(ctx, q, args).Scan(
		&stats.Count, &stats.Mean, &stats.Median, &stats.StdDev,
		&stats.P10, &stats.P90, &stats.Min, &stats.Max,
		&unit,
	)
	if err != nil {
		return MetricStats{}, "", fmt.Errorf("querying metric stats: %w", err)
	}
	return stats, unit, nil
}

func (s *Store) queryScatter(ctx context.Context, baseCTE string, args pgx.NamedArgs, mean, stddev float64) ([]ScatterPoint, error) {
	scatterArgs := copyArgs(args)
	scatterArgs["mean"] = mean
	scatterArgs["outlier_threshold"] = float64(outlierSigma) * stddev

	// Per-host rows order by hostname; aggregate rows (hostname IS NULL) order by run_id
	// so the sort is deterministic regardless of metric type.
	q := fmt.Sprintf(`WITH %s
		SELECT
			hostname,
			run_id,
			test_timestamp,
			value_numeric,
			ABS(value_numeric - @mean) > @outlier_threshold AS is_outlier
		FROM base
		ORDER BY test_timestamp ASC, COALESCE(hostname, run_id) ASC`, baseCTE)

	rows, err := s.pool.Query(ctx, q, scatterArgs)
	if err != nil {
		return nil, fmt.Errorf("querying scatter points: %w", err)
	}

	points, err := pgx.CollectRows(rows, pgx.RowToStructByName[ScatterPoint])
	if err != nil {
		return nil, fmt.Errorf("collecting scatter points: %w", err)
	}
	return points, nil
}

func (s *Store) queryTrend(ctx context.Context, baseCTE string, args pgx.NamedArgs) ([]TrendBucket, error) {
	q := fmt.Sprintf(`WITH %s
		SELECT
			bucket,
			PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY value_numeric) AS median,
			PERCENTILE_CONT(0.9) WITHIN GROUP (ORDER BY value_numeric) AS p90,
			MAX(value_numeric) AS max
		FROM base
		GROUP BY bucket
		ORDER BY bucket ASC`, baseCTE)

	rows, err := s.pool.Query(ctx, q, args)
	if err != nil {
		return nil, fmt.Errorf("querying trend buckets: %w", err)
	}

	buckets, err := pgx.CollectRows(rows, pgx.RowToStructByName[TrendBucket])
	if err != nil {
		return nil, fmt.Errorf("collecting trend buckets: %w", err)
	}
	return buckets, nil
}

func (s *Store) queryHistogram(ctx context.Context, baseCTE string, args pgx.NamedArgs, stats MetricStats) ([]HistBucket, error) {
	if stats.Min == stats.Max {
		// Single distinct value — WIDTH_BUCKET would produce overflow buckets;
		// return one synthetic bucket so callers always get a usable result.
		return []HistBucket{{Low: stats.Min, High: stats.Min + 1, Count: stats.Count}}, nil
	}

	histArgs := copyArgs(args)
	histArgs["min_val"] = stats.Min
	histArgs["max_val"] = stats.Max
	histArgs["num_buckets"] = histogramBuckets

	// LEAST(..., @num_buckets) clamps the overflow bucket (value = max) to the
	// last real bucket rather than returning bucket num_buckets+1.
	q := fmt.Sprintf(`WITH %s
		SELECT
			LEAST(WIDTH_BUCKET(value_numeric, @min_val, @max_val, @num_buckets), @num_buckets) AS bnum,
			COUNT(*)
		FROM base
		GROUP BY bnum
		ORDER BY bnum ASC`, baseCTE)

	rows, err := s.pool.Query(ctx, q, histArgs)
	if err != nil {
		return nil, fmt.Errorf("querying histogram: %w", err)
	}
	defer rows.Close()

	width := (stats.Max - stats.Min) / float64(histogramBuckets)

	// Collect sparse DB results into a map, then emit all histogramBuckets bins in
	// order so callers always receive a contiguous slice with zero-count gaps filled in.
	counts := make(map[int]int, histogramBuckets)
	for rows.Next() {
		var bnum, count int
		if err := rows.Scan(&bnum, &count); err != nil {
			return nil, fmt.Errorf("scanning histogram bucket: %w", err)
		}
		counts[bnum] = count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	buckets := make([]HistBucket, histogramBuckets)
	for i := range buckets {
		bnum := i + 1
		buckets[i] = HistBucket{
			Low:   stats.Min + float64(i)*width,
			High:  stats.Min + float64(bnum)*width,
			Count: counts[bnum],
		}
	}
	return buckets, nil
}

func (s *Store) queryBoxPlot(ctx context.Context, baseCTE string, args pgx.NamedArgs, mean, stddev float64) ([]BoxBucket, error) {
	boxArgs := copyArgs(args)
	boxArgs["mean"] = mean
	boxArgs["outlier_threshold"] = float64(outlierSigma) * stddev

	// COALESCE on wmin/wmax handles the degenerate case where every value in a
	// bucket is an outlier, falling back to the absolute min/max so the chart
	// always has a valid whisker range.
	q := fmt.Sprintf(`WITH %s
		SELECT
			bucket,
			COALESCE(
				PERCENTILE_CONT(0.25) WITHIN GROUP (ORDER BY value_numeric) FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold),
				PERCENTILE_CONT(0.25) WITHIN GROUP (ORDER BY value_numeric)
			) AS q1,
			COALESCE(
				PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY value_numeric) FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold),
				PERCENTILE_CONT(0.5) WITHIN GROUP (ORDER BY value_numeric)
			) AS median,
			COALESCE(
				PERCENTILE_CONT(0.75) WITHIN GROUP (ORDER BY value_numeric) FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold),
				PERCENTILE_CONT(0.75) WITHIN GROUP (ORDER BY value_numeric)
			) AS q3,
			COALESCE(
				MIN(value_numeric) FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold),
				MIN(value_numeric)
			) AS wmin,
			COALESCE(
				MAX(value_numeric) FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold),
				MAX(value_numeric)
			) AS wmax,
			(array_agg(value_numeric ORDER BY value_numeric)
				FILTER (WHERE ABS(value_numeric - @mean) > @outlier_threshold))[1:%d] AS outliers,
			(array_agg(value_numeric ORDER BY random())
				FILTER (WHERE ABS(value_numeric - @mean) <= @outlier_threshold))[1:%d] AS items
		FROM base
		GROUP BY bucket
		ORDER BY bucket ASC`, baseCTE, maxOutliersFromDB, maxItemsPerBucket)

	rows, err := s.pool.Query(ctx, q, boxArgs)
	if err != nil {
		return nil, fmt.Errorf("querying box plot: %w", err)
	}

	buckets, err := pgx.CollectRows(rows, pgx.RowToStructByName[BoxBucket])
	if err != nil {
		return nil, fmt.Errorf("collecting box buckets: %w", err)
	}
	for i := range buckets {
		if len(buckets[i].Outliers) > maxOutliersPerBucket {
			buckets[i].Outliers = buckets[i].Outliers[:maxOutliersPerBucket]
			buckets[i].OutliersTruncated = true
		}
	}
	return buckets, nil
}

// copyArgs returns a shallow copy of a pgx.NamedArgs map so callers can add
// query-specific parameters without mutating the shared base args.
func copyArgs(src pgx.NamedArgs) pgx.NamedArgs {
	dst := make(pgx.NamedArgs, len(src)+4)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
