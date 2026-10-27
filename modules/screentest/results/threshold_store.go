// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// runBridgeCTE maps screentest_run_summaries.run_id (the child script-workflow
// RunID) to screentest_runs.run_id (the parent orchestration RunID). Tags
// attach to the parent; metrics nest under the child, so the per-config
// aggregate path needs this translation. DISTINCT defends against any future
// writer that records duplicate child run_ids — a duplicate would otherwise
// fanout the observations join.
const runBridgeCTE = `
	SELECT DISTINCT
		ngr.run_id            AS child_run_id,
		pr.screentest_run_id  AS parent_run_id
	FROM screentest_node_group_runs ngr
	JOIN screentest_phase_runs      pr ON pr.id = ngr.phase_run_id AND pr.tenant_uuid = ngr.tenant_uuid
	WHERE ngr.run_id IS NOT NULL
	  AND ngr.tenant_uuid = @tenant_uuid
`

// runTagsCTE extracts hw_config: / sw_config: prefixed values, one row per
// parent run. screentest_tags.value is CITEXT, so the LIKE matches case-
// insensitively; the 'i' flag on regexp_replace keeps prefix stripping
// symmetric. NULLIF coerces empty payloads (e.g. a literal "hw_config:")
// back to NULL so they don't seed per-config rows keyed on "". MAX picks one
// value when a run has multiple tags of the same prefix — a data anomaly
// that should not drive duplicate aggregate rows.
const runTagsCTE = `
	SELECT
		srt.run_id,
		MAX(NULLIF(regexp_replace(st.value, '^hw_config:', '', 'i'), '')) FILTER (WHERE st.value LIKE 'hw_config:%') AS hw_config,
		MAX(NULLIF(regexp_replace(st.value, '^sw_config:', '', 'i'), '')) FILTER (WHERE st.value LIKE 'sw_config:%') AS sw_config
	FROM screentest_run_tag srt
	JOIN screentest_tags    st ON srt.tag_id = st.id AND st.tenant_uuid = srt.tenant_uuid
	WHERE (st.value LIKE 'hw_config:%' OR st.value LIKE 'sw_config:%')
	  AND srt.tenant_uuid = @tenant_uuid
	GROUP BY srt.run_id
`

// observationsCTE joins each metric observation with its run's hw_config /
// sw_config via the bridge. LEFT JOINs are deliberate: observations whose
// runs lack a bridge entry or lack tags still feed the global rollup with
// NULL hw/sw, instead of being dropped from the result set entirely.
const observationsCTE = `
	SELECT
		m.id           AS metric_id,
		m.hostname     AS hostname,
		m.summary_id   AS summary_id,
		r.test_name,
		m.metric_name,
		m.value_numeric,
		m.unit,
		rt.hw_config,
		rt.sw_config
	FROM screentest_run_result_metrics m
	JOIN screentest_run_results   r  ON r.id = m.result_id AND r.tenant_uuid = m.tenant_uuid
	JOIN screentest_run_summaries s  ON s.id = r.summary_id AND s.tenant_uuid = r.tenant_uuid
	LEFT JOIN run_bridge          rb ON rb.child_run_id = s.run_id
	LEFT JOIN run_tags            rt ON rt.run_id = rb.parent_run_id
	WHERE m.value_numeric IS NOT NULL
	  AND m.tenant_uuid = @tenant_uuid
`

// activeThresholdsCTE projects the currently-active threshold for each
// (test_name, metric_name, hardware_config, software_config) tuple.
const activeThresholdsCTE = `
	SELECT
		id,
		test_name,
		metric_name,
		hardware_config,
		software_config,
		threshold_min,
		threshold_max,
		unit,
		sample_count,
		sample_mean,
		sample_stddev,
		generated_at
	FROM screentest_dynamic_thresholds
	WHERE active = TRUE
	  AND tenant_uuid = @tenant_uuid
`

// parentRunsCTE enriches each observation with its summary's test_timestamp
// and the orchestration's parent run_id (resolving the child→parent mapping
// via run_bridge when present).
//
// Depends on: observations CTE.
const parentRunsCTE = `
	SELECT
		o.metric_id,
		o.hostname,
		o.test_name,
		o.metric_name,
		o.value_numeric,
		o.unit,
		o.hw_config,
		o.sw_config,
		s.test_timestamp,
		COALESCE(rb.parent_run_id, s.run_id) AS parent_run_id
	-- s.tenant_uuid = @tenant_uuid is belt-and-suspenders: observations is
	-- already tenant-scoped, so every o.summary_id is a this-tenant summary.
	FROM observations o
	JOIN screentest_run_summaries s  ON s.id = o.summary_id AND s.tenant_uuid = @tenant_uuid
	LEFT JOIN run_bridge          rb ON rb.child_run_id = s.run_id
`

// resolvedThresholdsCTE applies the per-config-vs-global threshold
// preference rule to each parent_runs row.
//
// Depends on: parent_runs and active_thresholds CTEs.
const resolvedThresholdsCTE = `
	SELECT
		pr.*,
		COALESCE(pc.threshold_min, g.threshold_min) AS min_b,
		COALESCE(pc.threshold_max, g.threshold_max) AS max_b,
		COALESCE(pc.hardware_config, g.hardware_config) AS hw_b,
		COALESCE(pc.software_config, g.software_config) AS sw_b,
		COALESCE(pc.unit, g.unit, pr.unit) AS unit_b,
		(pc.id IS NOT NULL OR g.id IS NOT NULL) AS has_threshold
	FROM parent_runs pr
	LEFT JOIN active_thresholds pc
		ON pc.test_name        = pr.test_name
	   AND pc.metric_name      = pr.metric_name
	   AND pc.hardware_config  = pr.hw_config
	   AND pc.software_config  = pr.sw_config
	   AND pr.hw_config IS NOT NULL
	   AND pr.sw_config IS NOT NULL
	LEFT JOIN active_thresholds g
		ON g.test_name         = pr.test_name
	   AND g.metric_name       = pr.metric_name
	   AND g.hardware_config  IS NULL
	   AND g.software_config  IS NULL
`

// GetMetricAggregates computes per-group summary statistics over historical
// metric observations. Returns one row per (test_name, metric_name) for the
// global aggregate plus one row per (test_name, metric_name, hw_config,
// sw_config) for runs tagged with both hw_config:X and sw_config:Y. Groups
// with count < minSamples or stddev <= 0 (or NULL) are excluded.
//
// minSamples must be >= 1.
//
// GROUPING SETS computes both rollups in one pass. HAVING keeps the global
// rollup row (GROUPING(hw_config, sw_config) = 3) and per-config rows where
// both tags are present, dropping partially-tagged runs. MAX(unit) assumes
// one unit per (test, metric) by producer convention; mixed units in the
// same group would silently blend incomparable scales.
func (s *Store) GetMetricAggregates(ctx context.Context, minSamples int) ([]MetricAggregate, error) {
	if minSamples < 1 {
		return nil, fmt.Errorf("%w: minSamples must be >= 1, got %d", ErrInvalidInput, minSamples)
	}

	query := fmt.Sprintf(`
		WITH run_bridge   AS (%s),
		     run_tags     AS (%s),
		     observations AS (%s)
		SELECT
			test_name,
			metric_name,
			hw_config                          AS hardware_config,
			sw_config                          AS software_config,
			AVG(value_numeric)::float8         AS mean,
			STDDEV_SAMP(value_numeric)::float8 AS stddev,
			COUNT(*)::bigint                   AS sample_count,
			MAX(unit)                          AS unit
		FROM observations
		GROUP BY GROUPING SETS (
			(test_name, metric_name),
			(test_name, metric_name, hw_config, sw_config)
		)
		HAVING COUNT(*) >= @min_samples
		   AND STDDEV_SAMP(value_numeric) > 0
		   AND (GROUPING(hw_config, sw_config) = 3
		        OR (hw_config IS NOT NULL AND sw_config IS NOT NULL))
		ORDER BY test_name, metric_name, hardware_config NULLS FIRST, software_config NULLS FIRST
	`, runBridgeCTE, runTagsCTE, observationsCTE)

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{
		"min_samples": minSamples,
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("querying metric aggregates: %w", err)
	}
	aggregates, err := pgx.CollectRows(rows, pgx.RowToStructByName[MetricAggregate])
	if err != nil {
		return nil, fmt.Errorf("collecting metric aggregates: %w", err)
	}
	return aggregates, nil
}

// GetAvailableConfigPairs returns the distinct (hw_config, sw_config) tuples
// observed in screentest_tags where both tags are present on the same run.
// Sorted by (hardware_config, software_config). Returns an empty slice when
// no qualifying pairs exist.
func (s *Store) GetAvailableConfigPairs(ctx context.Context) ([]ConfigPair, error) {
	const query = `
		SELECT DISTINCT
			regexp_replace(hw.value, '^hw_config:', '', 'i') AS hardware_config,
			regexp_replace(sw.value, '^sw_config:', '', 'i') AS software_config
		FROM   screentest_tags hw
		JOIN   screentest_run_tag hw_bridge ON hw_bridge.tag_id = hw.id AND hw_bridge.tenant_uuid = hw.tenant_uuid
		JOIN   screentest_run_tag sw_bridge ON sw_bridge.run_id = hw_bridge.run_id AND sw_bridge.tenant_uuid = hw_bridge.tenant_uuid
		JOIN   screentest_tags sw           ON sw.id = sw_bridge.tag_id AND sw.tenant_uuid = sw_bridge.tenant_uuid
		WHERE  hw.tenant_uuid = @tenant_uuid
		  AND  hw.value LIKE 'hw_config:%'
		  AND  sw.value LIKE 'sw_config:%'
		  AND  regexp_replace(hw.value, '^hw_config:', '', 'i') <> ''
		  AND  regexp_replace(sw.value, '^sw_config:', '', 'i') <> ''
		ORDER BY hardware_config, software_config
	`
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, query,
		pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return nil, fmt.Errorf("querying config pairs: %w", err)
	}
	pairs, err := pgx.CollectRows(rows, pgx.RowToStructByName[ConfigPair])
	if err != nil {
		return nil, fmt.Errorf("collecting config pairs: %w", err)
	}
	return pairs, nil
}

// GetMetricAggregatesForConfigs computes per-(test_name, metric_name,
// hw_config, sw_config) summary statistics over historical metric
// observations, restricted to runs whose (hw_config, sw_config) tuple is in
// the supplied configs list. Empty/nil input returns (nil, nil). No
// minimum-sample filter applies — single-sample groups are returned for
// cross-config comparison.
//
// Duplicate tuples in the input are deduplicated server-side.
//
// StdDev contract: returned as 0.0 in two distinct cases callers must
// disambiguate via SampleCount:
//   - SampleCount == 1: variance is undefined (single sample). Treat as
//     "not available," not as "zero variance."
//   - SampleCount  > 1: all observations were identical (true zero variance).
func (s *Store) GetMetricAggregatesForConfigs(ctx context.Context, configs []ConfigPair) ([]MetricAggregate, error) {
	if len(configs) == 0 {
		return nil, nil
	}

	seen := make(map[ConfigPair]struct{}, len(configs))
	hwDedup := make([]string, 0, len(configs))
	swDedup := make([]string, 0, len(configs))
	for _, c := range configs {
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		hwDedup = append(hwDedup, c.HardwareConfig)
		swDedup = append(swDedup, c.SoftwareConfig)
	}

	query := fmt.Sprintf(`
		WITH run_bridge   AS (%s),
		     run_tags     AS (%s),
		     observations AS (%s)
		SELECT
			test_name,
			metric_name,
			hw_config                                       AS hardware_config,
			sw_config                                       AS software_config,
			AVG(value_numeric)::float8                      AS mean,
			COALESCE(STDDEV_SAMP(value_numeric), 0)::float8 AS stddev,
			COUNT(*)::bigint                                AS sample_count,
			MAX(unit)                                       AS unit
		FROM observations
		WHERE hw_config IS NOT NULL
		  AND sw_config IS NOT NULL
		  AND (hw_config, sw_config) IN (
		      SELECT * FROM UNNEST(@hw_configs::text[], @sw_configs::text[])
		  )
		GROUP BY test_name, metric_name, hw_config, sw_config
		ORDER BY test_name, metric_name, hardware_config, software_config
	`, runBridgeCTE, runTagsCTE, observationsCTE)

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, query, pgx.NamedArgs{
		"hw_configs":  hwDedup,
		"sw_configs":  swDedup,
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("querying metric aggregates for configs: %w", err)
	}
	aggregates, err := pgx.CollectRows(rows, pgx.RowToStructByName[MetricAggregate])
	if err != nil {
		return nil, fmt.Errorf("collecting metric aggregates for configs: %w", err)
	}
	return aggregates, nil
}

// validateFinite rejects non-finite *float64 values because PostgreSQL
// DOUBLE PRECISION accepts NaN/±Inf silently and poisons downstream
// aggregates and comparisons.
func validateFinite(vals ...*float64) error {
	for _, v := range vals {
		if v == nil {
			continue
		}
		if math.IsNaN(*v) || math.IsInf(*v, 0) {
			return fmt.Errorf("%w: float64 value is non-finite: %v", ErrInvalidInput, *v)
		}
	}
	return nil
}

// SetActiveThresholds makes the given set the active set for each
// (test_name, metric_name, hardware_config, software_config) tuple, scoped to
// the caller's tenant (resolved from context).
//
// Implemented as two statements in a transaction. The UPDATE flips
// active=FALSE only for this tenant's rows whose input has new values at the
// same key; rows with matching values stay untouched (idempotency skip). The
// INSERT...SELECT then writes a new active row for each input whose key
// has no current active row for this tenant — covering both genuinely-new keys
// and keys whose stale row was just deactivated. Row-form IS NOT DISTINCT FROM
// handles NULL hw/sw matching; both statements are tenant-scoped so a same-key
// active row in another tenant neither gets deactivated nor suppresses this
// tenant's insert. The tenant-leading partial unique index keeps the
// post-insert state legal per tenant.
func (s *Store) SetActiveThresholds(ctx context.Context, thresholds []*DynamicThreshold) error {
	if len(thresholds) == 0 {
		return nil
	}

	for i, th := range thresholds {
		if th == nil {
			return fmt.Errorf("threshold[%d]: nil", i)
		}
		if err := th.Validate(); err != nil {
			return fmt.Errorf("threshold[%d]: %w", i, err)
		}
		if err := validateFinite(th.ThresholdMin, th.ThresholdMax, th.SampleMean, th.SampleStdDev); err != nil {
			return fmt.Errorf("threshold[%d]: %w", i, err)
		}
	}

	n := len(thresholds)
	testNames := make([]string, n)
	metricNames := make([]string, n)
	hwConfigs := make([]*string, n)
	swConfigs := make([]*string, n)
	thresholdMins := make([]*float64, n)
	thresholdMaxs := make([]*float64, n)
	units := make([]*string, n)
	sampleCounts := make([]*int, n)
	sampleMeans := make([]*float64, n)
	sampleStddevs := make([]*float64, n)
	generatedAts := make([]time.Time, n)
	expiresAts := make([]*time.Time, n)
	createdBys := make([]string, n)
	notesArr := make([]*string, n)
	for i, th := range thresholds {
		testNames[i] = th.TestName
		metricNames[i] = th.MetricName
		hwConfigs[i] = th.HardwareConfig
		swConfigs[i] = th.SoftwareConfig
		thresholdMins[i] = th.ThresholdMin
		thresholdMaxs[i] = th.ThresholdMax
		units[i] = th.Unit
		sampleCounts[i] = th.SampleCount
		sampleMeans[i] = th.SampleMean
		sampleStddevs[i] = th.SampleStdDev
		generatedAts[i] = th.GeneratedAt
		expiresAts[i] = th.ExpiresAt
		createdBys[i] = th.CreatedBy
		notesArr[i] = th.Notes
	}

	// inputRelation materializes the caller's slice as a relation aliased
	// `i`, shared by the UPDATE and INSERT below. All 14 columns are
	// projected; the UPDATE only references the 10 key+value-diff columns
	// but the extra columns are harmless.
	const inputRelation = `
		UNNEST(
			@test_names::text[],            @metric_names::text[],
			@hw_configs::text[],            @sw_configs::text[],
			@threshold_mins::float8[],      @threshold_maxs::float8[],
			@units::citext[],
			@sample_counts::int[],          @sample_means::float8[],   @sample_stddevs::float8[],
			@generated_ats::timestamptz[],  @expires_ats::timestamptz[],
			@created_bys::text[],           @notes_arr::text[]
		) AS i(test_name, metric_name, hardware_config, software_config,
		       threshold_min, threshold_max, unit,
		       sample_count, sample_mean, sample_stddev,
		       generated_at, expires_at, created_by, notes)
	`

	// deactivateSQL flips active=FALSE for active rows whose input has
	// the same key but different values. Unchanged values stay active —
	// that's the idempotency skip. ROW(...) IS NOT DISTINCT FROM gives
	// NULL-safe key matching; ROW(...) IS DISTINCT FROM detects any
	// field difference.
	deactivateSQL := fmt.Sprintf(`
		UPDATE screentest_dynamic_thresholds AS dt
		SET    active = FALSE, updated_at = NOW()
		FROM   %s
		WHERE  dt.active
		  AND  dt.tenant_uuid = @tenant_uuid
		  AND  (dt.test_name, dt.metric_name, dt.hardware_config, dt.software_config)
		         IS NOT DISTINCT FROM
		       (i.test_name,  i.metric_name,  i.hardware_config,  i.software_config)
		  AND  (dt.threshold_min, dt.threshold_max, dt.unit,
		        dt.sample_count, dt.sample_mean, dt.sample_stddev)
		         IS DISTINCT FROM
		       (i.threshold_min,  i.threshold_max,  i.unit,
		        i.sample_count,   i.sample_mean,    i.sample_stddev)
	`, inputRelation)

	// insertSQL writes a new active row for each input whose key has no
	// current active row — which, after the UPDATE above, covers both
	// genuinely-new keys and keys whose stale row was just deactivated.
	// active is hardcoded TRUE — the caller's Active field is ignored
	// on the write path because the method's contract is to make these
	// the active set.
	insertSQL := fmt.Sprintf(`
		INSERT INTO screentest_dynamic_thresholds
			(tenant_uuid, test_name, metric_name, hardware_config, software_config,
			 threshold_min, threshold_max, unit,
			 sample_count, sample_mean, sample_stddev,
			 active, generated_at, expires_at, created_by, notes)
		SELECT @tenant_uuid, i.test_name, i.metric_name, i.hardware_config, i.software_config,
		       i.threshold_min, i.threshold_max, i.unit,
		       i.sample_count, i.sample_mean, i.sample_stddev,
		       TRUE, i.generated_at, i.expires_at, i.created_by, i.notes
		FROM   %s
		LEFT JOIN screentest_dynamic_thresholds AS existing
		  ON   existing.active
		  AND  existing.tenant_uuid = @tenant_uuid
		  AND  (existing.test_name, existing.metric_name, existing.hardware_config, existing.software_config)
		         IS NOT DISTINCT FROM
		       (i.test_name, i.metric_name, i.hardware_config, i.software_config)
		WHERE  existing.id IS NULL
	`, inputRelation)

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	args := pgx.NamedArgs{
		// Scopes the deactivate and the insert's LEFT JOIN existing so another
		// tenant's same-key active row is neither deactivated nor treated as existing.
		"tenant_uuid":    tenantUUID,
		"test_names":     testNames,
		"metric_names":   metricNames,
		"hw_configs":     hwConfigs,
		"sw_configs":     swConfigs,
		"threshold_mins": thresholdMins,
		"threshold_maxs": thresholdMaxs,
		"units":          units,
		"sample_counts":  sampleCounts,
		"sample_means":   sampleMeans,
		"sample_stddevs": sampleStddevs,
		"generated_ats":  generatedAts,
		"expires_ats":    expiresAts,
		"created_bys":    createdBys,
		"notes_arr":      notesArr,
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, deactivateSQL, args); err != nil {
		return fmt.Errorf("deactivate stale thresholds: %w", err)
	}
	if _, err := tx.Exec(ctx, insertSQL, args); err != nil {
		return fmt.Errorf("insert active thresholds: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

const (
	maxLookbackDays = 365

	// maxOutlierRows is the hard row cap on the outlier query.
	maxOutlierRows = 5000
)

// outlierQuery returns metric observations outside the active threshold
// band, ordered by recency and capped at @row_cap.
//
// Depends on: run_bridge, run_tags, observations, active_thresholds,
// parent_runs, resolved_thresholds CTEs.
const outlierQuery = `
	WITH run_bridge          AS (` + runBridgeCTE + `),
	     run_tags            AS (` + runTagsCTE + `),
	     observations        AS (` + observationsCTE + `),
	     active_thresholds   AS (` + activeThresholdsCTE + `),
	     parent_runs         AS (` + parentRunsCTE + `),
	     resolved_thresholds AS (` + resolvedThresholdsCTE + `)
	SELECT
		hostname,
		test_name,
		metric_name,
		hw_b           AS hardware_config,
		sw_b           AS software_config,
		value_numeric  AS value,
		min_b          AS threshold_min,
		max_b          AS threshold_max,
		unit_b         AS unit,
		parent_run_id  AS run_id,
		test_timestamp AS timestamp
	FROM resolved_thresholds
	WHERE has_threshold
	  AND test_timestamp > NOW() - make_interval(days => @lookback_days)
	  AND (
	      (min_b IS NOT NULL AND value_numeric < min_b)
	   OR (max_b IS NOT NULL AND value_numeric > max_b)
	  )
	ORDER BY test_timestamp DESC, metric_id DESC
	LIMIT @row_cap
`

// GetOutliers returns metric observations whose value falls outside the
// active threshold band for the observation's group. Per-config thresholds
// take precedence over global. The second return value is true when the
// underlying query hit maxOutlierRows. Returns an empty (non-nil) slice
// when no observations fall outside bounds; nil is reserved for error
// cases.
//
// lookbackDays must be >= 1 (rejected with ErrInvalidInput) and is
// silently clamped to maxLookbackDays.
func (s *Store) GetOutliers(ctx context.Context, lookbackDays int) ([]OutlierResult, bool, error) {
	return s.getOutliers(ctx, lookbackDays, maxOutlierRows)
}

// getOutliers is the cap-parameterized form. Fetches cap+1 rows so it can
// distinguish "exactly cap real outliers" from "more than cap."
func (s *Store) getOutliers(ctx context.Context, lookbackDays int, rowCap int) ([]OutlierResult, bool, error) {
	if lookbackDays < 1 {
		return nil, false, fmt.Errorf("%w: lookbackDays must be >= 1, got %d", ErrInvalidInput, lookbackDays)
	}
	if lookbackDays > maxLookbackDays {
		lookbackDays = maxLookbackDays
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := s.pool.Query(ctx, outlierQuery, pgx.NamedArgs{
		"lookback_days": lookbackDays,
		"row_cap":       rowCap + 1,
		// Scopes the active_thresholds, observations, run_bridge, run_tags, and
		// parent_runs CTEs to the caller's tenant.
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, false, fmt.Errorf("querying outliers: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByName[OutlierResult])
	if err != nil {
		return nil, false, fmt.Errorf("collecting outliers: %w", err)
	}
	truncated := len(out) > rowCap
	if truncated {
		out = out[:rowCap]
	}
	if out == nil {
		out = []OutlierResult{}
	}
	return out, truncated, nil
}

// thresholdLookupQuery returns the single active threshold for a
// (test_name, metric_name), preferring the per-config row over the global
// (NULL/NULL) row. A NULL @hw_config or @sw_config disables the per-config
// branch — SQL "= NULL" is never true — so callers pass NULL rather than a
// separate flag when no config is requested. ORDER BY hardware_config NULLS
// LAST ranks the per-config row (non-NULL hw) ahead of the global row so
// LIMIT 1 applies the preference rule. Served by
// idx_threshold_active_lookup (partial, active = TRUE).
//
// All db-tagged DynamicThreshold columns are projected because
// pgx.RowToAddrOfStructByName fails on any missing column.
const thresholdLookupQuery = `
	SELECT
		id, test_name, metric_name, hardware_config, software_config,
		threshold_min, threshold_max, unit,
		sample_count, sample_mean, sample_stddev,
		active, generated_at, expires_at, created_by, notes,
		created_at, updated_at
	FROM screentest_dynamic_thresholds
	WHERE active = TRUE
	  AND tenant_uuid = @tenant_uuid
	  AND test_name   = @test_name
	  AND metric_name = @metric_name
	  AND (
	      (hardware_config = @hw_config AND software_config = @sw_config)
	   OR (hardware_config IS NULL AND software_config IS NULL)
	  )
	ORDER BY hardware_config NULLS LAST
	LIMIT 1
`

// ErrThresholdNotFound indicates no active threshold exists for the
// requested (test_name, metric_name).
var ErrThresholdNotFound = errors.New("threshold not found")

// GetThresholdForMetric returns the active threshold for (testName,
// metricName). When both hwConfig and swConfig are non-empty the matching
// per-config threshold is preferred; otherwise — including when only one
// side is provided — the global (NULL/NULL) threshold is returned. Returns
// an error wrapping ErrThresholdNotFound when no active threshold of either
// kind exists.
func (s *Store) GetThresholdForMetric(ctx context.Context, testName, metricName, hwConfig, swConfig string) (*DynamicThreshold, error) {
	if testName == "" {
		return nil, fmt.Errorf("%w: testName cannot be empty", ErrInvalidInput)
	}
	if metricName == "" {
		return nil, fmt.Errorf("%w: metricName cannot be empty", ErrInvalidInput)
	}

	// NULL (not "") for an absent config so the query's per-config branch
	// self-disables.
	var hwParam, swParam *string
	if hwConfig != "" {
		hwParam = &hwConfig
	}
	if swConfig != "" {
		swParam = &swConfig
	}

	rows, err := s.pool.Query(ctx, thresholdLookupQuery, pgx.NamedArgs{
		"tenant_uuid": tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		"test_name":   testName,
		"metric_name": metricName,
		"hw_config":   hwParam,
		"sw_config":   swParam,
	})
	if err != nil {
		return nil, fmt.Errorf("querying threshold for test %q metric %q: %w", testName, metricName, err)
	}
	th, err := pgx.CollectOneRow(rows, pgx.RowToAddrOfStructByName[DynamicThreshold])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: test %q metric %q", ErrThresholdNotFound, testName, metricName)
	}
	if err != nil {
		return nil, fmt.Errorf("collecting threshold for test %q metric %q: %w", testName, metricName, err)
	}
	return th, nil
}
