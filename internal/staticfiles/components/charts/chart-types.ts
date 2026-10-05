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
 * Chart.js dataset shapes consumed by the React chart components. These
 * types describe Chart.js axis-point pairs and nothing product-specific —
 * callers translate their own domain wire types into these shapes at the
 * call site.
 */

import type { ChartTheme } from './useChartTheme'

/**
 * Chart types whose `parsed` is `{x, y}` and whose dataset has a `label`.
 * The default cartesian tooltip renderer depends on both fields. Non-cartesian
 * chart types (boxplot, pie, etc.) must supply a custom `render` callback.
 *
 * Excludes 'bubble' even though it has a y axis — its `BubbleParsedData._custom`
 * conflicts with `BarParsedData._custom` under union-to-intersection, collapsing
 * the intersection to `never`. Add it back via a separate code path if a bubble
 * chart is introduced.
 */
export type CartesianChartType = 'line' | 'bar' | 'scatter'

export type ChartTimeUnit = 'hour' | 'day' | 'week' | 'month'

export type ScatterDataset = {
    label: string
    data: { x: number; y: number }[]
}

export type LineDataset = {
    label: string
    data: { x: Date; y: number }[]
}

export type BarDataset = {
    label: string
    data: { x: string; y: number }[]
}

/**
 * A single colored zone on a gauge chart. The range bounds are expressed in
 * the gauge's domain units (e.g. 0–100 for a percentage). Segments are
 * expected to be contiguous; the rendered arc length of each segment is
 * proportional to `range[1] - range[0]`.
 */
export type GaugeSegment = {
    label: string
    color: string
    range: [number, number]
    /** Replaces the default "{label}: {range_size}" hover text. */
    tooltip?: string
}

/**
 * Chart.js-compatible box plot input. Structurally compatible with
 * BoxPlotDataPoint from @sgratzl/chartjs-chart-boxplot (required min, max,
 * median, q1, q3; optional items and outliers arrays).
 */
export type BoxInput = {
    label: string
    min: number
    q1: number
    median: number
    q3: number
    max: number
    items?: number[]
    outliers?: number[]
}

/**
 * One series' datum at a forest-plot row: a point estimate at `value` with an
 * error interval `[lo, hi]` (caller precomputes, e.g. mean ± 1σ). `series` names
 * the series — it drives the color and legend entry; callers compose it from
 * their own domain (e.g. a "hw / sw" config label).
 */
export type ForestPlotPoint = {
    series: string
    value: number
    lo: number
    hi: number
}

/** One forest-plot row: a Y-axis category compared across series. */
export type ForestPlotRow = {
    label: string
    points: ForestPlotPoint[]
}

/** Subset of dataset fields required by ChartLegend. Callers pass their full dataset type directly. */
export type LegendDataset = {
    label: string
    color?: string
    /** When true, the dataset starts hidden. Changing this value resets all legend visibility state derived from the current dataset list. */
    hidden?: boolean
}

export type TooltipItem = {
    label: string
    color: string
    rawValue: number
    formattedValue: string
    /** Pre-computed percentage of total (pie slices, stacked bar segments). */
    percentage?: string
    /** Domain-specific extras (e.g., pie slice description from source data). */
    metadata?: Record<string, unknown>
}

/**
 * Tooltip context consumed by the default renderer.
 * - `header`: the tooltip's title line (typically an x-axis label).
 * - `items`: one entry per visible series. Hidden datasets are already
 *   filtered out by Chart.js's own tooltip plugin.
 * - `total`: sum of `rawValue` across `items`; undefined when empty or zero.
 * - `theme`: passed through for renderer use.
 */
export type TooltipCtx = {
    header?: string
    items: TooltipItem[]
    total?: number
    theme: ChartTheme
}

/**
 * Horizontal min/max band overlaid on a cartesian chart — control limits,
 * distribution envelopes, or any upper/lower reference range. `label`, when
 * present, is appended to the chart tooltip as a caption line; callers
 * compose domain wording (e.g. "UCL: … / LCL: …") themselves. `subLabel`,
 * when present, renders as a second caption row — used to convey provenance
 * (e.g. when the band was generated) separately from the bounds.
 */
export type ReferenceBand = {
    min: number
    max: number
    label?: string
    subLabel?: string
}
