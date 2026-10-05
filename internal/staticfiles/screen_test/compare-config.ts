// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Pure helpers for the config comparison page: (hw, sw) pair identity, URL
 * round-tripping, comparison-cell formatting, aggregate grouping, and the
 * forest-plot row transform. No React/DOM runtime dependencies (the
 * ForestPlotRow import is type-only) so the logic is unit-testable in isolation.
 */

import type {
    ForestPlotPoint,
    ForestPlotRow,
} from '../components/charts/chart-types.js'

/** A hardware/software config pair, in the page's camelCase shape. */
export type ConfigPair = {
    hwConfig: string
    swConfig: string
}

/**
 * One per-(test, metric, hw, sw) aggregate as returned by
 * `GET /api/v1/screen-test/metrics/compare` (snake_case wire shape). `stddev`
 * is 0 for both a single sample and true zero variance — disambiguate via
 * `sample_count`.
 */
export type MetricAggregate = {
    test_name: string
    metric_name: string
    hardware_config?: string
    software_config?: string
    mean: number
    stddev: number
    sample_count: number
    unit?: string
}

/** Stable identity for a pair: the `hw:sw` form the compare API expects. */
export function pairKey(pair: ConfigPair): string {
    return `${pair.hwConfig}:${pair.swConfig}`
}

/** Human-facing pair label shown in chips and table/legend headers. */
export function pairLabel(pair: ConfigPair): string {
    return `${pair.hwConfig} / ${pair.swConfig}`
}

// Tag values are constrained to this charset by the screentest_tags schema
// check. Rejecting anything else on parse means a hand-crafted URL cannot smuggle
// `&`/`#`/whitespace into a pair value that later gets reflected into a request.
const CONFIG_VALUE = /^[A-Za-z0-9_.-]+$/

/**
 * Parse repeated `config=<hw>:<sw>` query params into pairs, splitting on the
 * first colon only. Params missing a colon, with an empty side, or with a value
 * outside the tag charset are dropped (they cannot match a real tag and would
 * produce a 400 from the compare API).
 */
export function parseConfigParams(search: string): ConfigPair[] {
    const params = new URLSearchParams(search)
    const pairs: ConfigPair[] = []
    // Dedupe on pairKey: a hand-crafted ?config=A&config=A would otherwise yield
    // two table columns sharing the same id (pairKey), a React key collision in
    // DataTable. The backend dedupes for its query and ForestPlotChart dedupes
    // series via a Set, so the table is the only view that needs this.
    const seen = new Set<string>()
    for (const raw of params.getAll('config')) {
        const colon = raw.indexOf(':')
        if (colon <= 0) continue
        const hwConfig = raw.slice(0, colon)
        const swConfig = raw.slice(colon + 1)
        if (!CONFIG_VALUE.test(hwConfig) || !CONFIG_VALUE.test(swConfig)) {
            continue
        }
        const key = pairKey({ hwConfig, swConfig })
        if (seen.has(key)) continue
        seen.add(key)
        pairs.push({ hwConfig, swConfig })
    }
    return pairs
}

/**
 * Serialize pairs to repeated `config=<hw>:<sw>` params with literal colons.
 * Tag values are constrained to [A-Za-z0-9_.-] by the schema, so no
 * percent-encoding is needed (and URLSearchParams would encode the colon).
 */
export function serializeConfigParams(pairs: ConfigPair[]): string {
    return pairs
        .map(function pairParam(pair) {
            return `config=${pairKey(pair)}`
        })
        .join('&')
}

/** Format a comparison cell as `mean ± stddev <unit> (N)`, or `--` when absent. */
export function formatCell(agg: MetricAggregate | undefined): string {
    if (!agg) return '--'
    const unit = agg.unit ? ` ${agg.unit}` : ''
    return `${agg.mean.toFixed(2)} ± ${agg.stddev.toFixed(2)}${unit} (${agg.sample_count})`
}

/**
 * A (test, metric) comparison row: the aggregates for that pair, keyed by
 * `aggPairKey` so a caller can look up a specific (hw, sw) column via `pairKey`.
 */
export type MetricRow = {
    testName: string
    metricName: string
    byPair: Map<string, MetricAggregate>
}

/** The `hw:sw` key an aggregate contributes to — the same shape as `pairKey`. */
export function aggPairKey(agg: MetricAggregate): string {
    return `${agg.hardware_config}:${agg.software_config}`
}

/**
 * Collision-free (test, metric) identity. A delimiter string could collide with
 * a name that itself contains the delimiter; JSON encoding cannot.
 */
export function metricRowKey(testName: string, metricName: string): string {
    return JSON.stringify([testName, metricName])
}

/**
 * Group aggregates into one row per (test, metric), each carrying its
 * per-(hw, sw) aggregates. Shared by the compare table and the forest plot so
 * the two views group identically. Rows are sorted by their "test / metric"
 * label. Aggregates missing either config tag are dropped (they cannot key a
 * pair column).
 */
export function groupAggregatesByTestMetric(
    aggregates: MetricAggregate[]
): MetricRow[] {
    const byRow = new Map<string, MetricRow>()
    for (const agg of aggregates) {
        const key = metricRowKey(agg.test_name, agg.metric_name)
        let row = byRow.get(key)
        if (!row) {
            row = {
                testName: agg.test_name,
                metricName: agg.metric_name,
                byPair: new Map(),
            }
            byRow.set(key, row)
        }
        if (agg.hardware_config && agg.software_config) {
            row.byPair.set(aggPairKey(agg), agg)
        }
    }
    return Array.from(byRow.values()).sort((a, b) => {
        return `${a.testName} / ${a.metricName}`.localeCompare(
            `${b.testName} / ${b.metricName}`
        )
    })
}

/**
 * A forest plot scoped to one metric: its rows (one per test) all share the
 * metric's unit, so the chart's shared x-axis is meaningful. `unit` labels the
 * axis. Grouping by metric avoids plotting different-scale metrics (e.g. GB/s
 * vs us) on one axis, where the larger metric would flatten the smaller.
 */
export type ForestPlotGroup = {
    metricName: string
    unit?: string
    rows: ForestPlotRow[]
}

/**
 * Transform aggregates into one forest-plot group per metric. Within a group
 * there is one row per test, and one point per selected pair present in that
 * row, at `mean` with an interval of `mean ± 1σ` (`stddev == 0` collapses to a
 * point). Shares `groupAggregatesByTestMetric` so the table and charts never
 * diverge. Groups are sorted by metric name; empty rows (no data for any
 * selected pair) are dropped.
 */
export function aggregatesToForestPlotGroups(
    aggregates: MetricAggregate[],
    selectedPairs: ConfigPair[]
): ForestPlotGroup[] {
    const byMetric = new Map<string, ForestPlotGroup>()
    for (const row of groupAggregatesByTestMetric(aggregates)) {
        const points: ForestPlotPoint[] = []
        let unit: string | undefined
        for (const pair of selectedPairs) {
            const agg = row.byPair.get(pairKey(pair))
            if (!agg) continue
            if (unit === undefined && agg.unit) unit = agg.unit
            points.push({
                series: pairLabel(pair),
                value: agg.mean,
                lo: agg.mean - agg.stddev,
                hi: agg.mean + agg.stddev,
            })
        }
        if (points.length === 0) continue
        let group = byMetric.get(row.metricName)
        if (!group) {
            group = { metricName: row.metricName, unit, rows: [] }
            byMetric.set(row.metricName, group)
        } else if (group.unit === undefined && unit !== undefined) {
            group.unit = unit
        }
        group.rows.push({ label: row.testName, points })
    }
    return Array.from(byMetric.values()).sort(function byMetricName(a, b) {
        return a.metricName.localeCompare(b.metricName)
    })
}
