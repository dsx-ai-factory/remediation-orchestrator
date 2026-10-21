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
 * Generic horizontal forest plot: one row per Y-axis category; each series is a
 * colored point at its estimate with error whiskers at [lo, hi], via
 * chartjs-chart-error-bars (see register-error-bars). Rows sit at integer y
 * positions with a label tick callback (numeric coords keep scatter typing and
 * positioning simple); the value axis (x) bounds are set explicitly so whisker
 * ends are never cropped. Callers compose their own row labels and series names.
 */

import './register-error-bars'
import './crosshair-plugin'
import { useCallback, useMemo, type ReactNode } from 'react'
import { Chart } from 'react-chartjs-2'
import type { ChartOptions, TooltipModel } from 'chart.js'
import { ChartCard } from './ChartCard'
import type { ChartCardProps } from './ChartCard'
import type { ForestPlotRow } from './chart-types'
import { useChartTheme } from './useChartTheme'
import { useChartLegend } from './useChartLegend'
import { ChartLegend } from './ChartLegend'
import { getBaseOptions, themedYAxis } from './chart-options'
import type { BaseChartOptions } from './chart-options'
import { useChartTooltip } from './chart-tooltip'

function formatValue(v: number, fmt?: (v: number) => string): string {
    if (!Number.isFinite(v)) return '—'
    return fmt ? fmt(v) : v.toFixed(2)
}

function renderForestPlotTooltip(
    t: TooltipModel<'scatterWithErrorBars'>,
    rows: ForestPlotRow[],
    valueFormatter?: (value: number) => string
): ReactNode {
    const raw = t.dataPoints[0]?.raw as
        { x: number; y: number; xMin: number; xMax: number } | undefined
    if (!raw) return null
    const rowLabel = rows[raw.y]?.label ?? ''
    const seriesLabel = t.dataPoints[0]?.dataset?.label ?? ''
    return (
        <div nve-layout="column gap:xs">
            {rowLabel ? (
                <span nve-text="body sm medium">{rowLabel}</span>
            ) : null}
            <span nve-text="body sm">{seriesLabel}</span>
            <span nve-text="body sm">
                value: <strong>{formatValue(raw.x, valueFormatter)}</strong>
            </span>
            <span nve-text="body sm">
                [{formatValue(raw.xMin, valueFormatter)},{' '}
                {formatValue(raw.xMax, valueFormatter)}]
            </span>
        </div>
    )
}

export function ForestPlotChart({
    rows,
    xAxisLabel,
    valueFormatter,
    baseOptions = getBaseOptions,
    showLegend = true,
    legendMaxRows,
    onVisibleDatasetsChange,
    showTooltip = true,
    ...cardProps
}: Omit<ChartCardProps, 'children' | 'legend'> & {
    rows: ForestPlotRow[]
    xAxisLabel?: string
    valueFormatter?: (value: number) => string
    baseOptions?: () => BaseChartOptions
    showLegend?: boolean
    legendMaxRows?: number
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
    showTooltip?: boolean
}) {
    const theme = useChartTheme()

    // Stable, ordered set of series across all rows — one dataset (color) each.
    const seriesOrder = useMemo(
        function computeSeriesOrder() {
            const seen = new Set<string>()
            for (const row of rows) {
                for (const p of row.points) {
                    seen.add(p.series)
                }
            }
            return Array.from(seen)
        },
        [rows]
    )

    const legendDatasets = useMemo(
        function buildLegendDatasets() {
            return seriesOrder.map((series, i) => {
                return {
                    label: series,
                    color: theme.brandColors[i % theme.brandColors.length],
                }
            })
        },
        [seriesOrder, theme]
    )

    const { hidden, legendProps } = useChartLegend({
        datasets: legendDatasets,
        showLegend,
        onVisibleDatasetsChange,
    })

    const render = useCallback(
        function renderTooltip(
            t: TooltipModel<'scatterWithErrorBars'>
        ): ReactNode {
            return renderForestPlotTooltip(t, rows, valueFormatter)
        },
        [rows, valueFormatter]
    )
    const tooltip = useChartTooltip<'scatterWithErrorBars'>({
        theme,
        valueFormatter,
        render,
    })

    const data = useMemo(
        function buildData() {
            return {
                datasets: seriesOrder.map((series, i) => {
                    const color =
                        theme.brandColors[i % theme.brandColors.length]
                    const points = rows.flatMap((row, ri) => {
                        const match = row.points.find((p) => {
                            return p.series === series
                        })
                        if (!match) return []
                        // yMin/yMax equal the row index → no vertical whisker;
                        // only the horizontal [lo, hi] interval is drawn.
                        return [
                            {
                                x: match.value,
                                y: ri,
                                xMin: match.lo,
                                xMax: match.hi,
                                yMin: ri,
                                yMax: ri,
                            },
                        ]
                    })
                    // Whiskers in the series color (lightly transparent) rather
                    // than the plugin default, which matches the grid and
                    // disappears.
                    const whiskerColor = `color-mix(in srgb, ${color} 70%, transparent)`
                    return {
                        label: series,
                        data: points,
                        backgroundColor: color,
                        borderColor: color,
                        pointBackgroundColor: color,
                        pointBorderColor: color,
                        pointRadius: 4,
                        pointHoverRadius: 6,
                        errorBarColor: whiskerColor,
                        errorBarWhiskerColor: whiskerColor,
                        errorBarLineWidth: 1.5,
                        errorBarWhiskerLineWidth: 1.5,
                        hidden: hidden.has(i),
                    }
                }),
            }
        },
        [rows, seriesOrder, theme, hidden]
    )

    const bounds = useMemo(
        function computeBounds() {
            let lo = Infinity
            let hi = -Infinity
            for (const row of rows) {
                for (const p of row.points) {
                    if (p.lo < lo) lo = p.lo
                    if (p.hi > hi) hi = p.hi
                    if (p.value < lo) lo = p.value
                    if (p.value > hi) hi = p.value
                }
            }
            if (!Number.isFinite(lo) || !Number.isFinite(hi)) return null
            const padding = (hi - lo) * 0.05 || 1
            return { min: lo - padding, max: hi + padding }
        },
        [rows]
    )

    const options = useMemo<ChartOptions<'scatterWithErrorBars'>>(
        function buildOptions() {
            const base = baseOptions()
            const yBase = themedYAxis(theme)
            return {
                ...base,
                interaction: { mode: 'nearest', intersect: true },
                plugins: {
                    ...base.plugins,
                    ...(showTooltip
                        ? { crosshair: { theme }, ...tooltip.plugin }
                        : {}),
                },
                scales: {
                    x: {
                        ...themedYAxis(theme, {
                            label: xAxisLabel,
                            valueFormatter,
                        }),
                        min: bounds?.min,
                        max: bounds?.max,
                    },
                    y: {
                        // Reuse themedYAxis for the shared color/font/grid/border
                        // tokens; override only what makes this a categorical row
                        // axis (one integer tick per row with a label callback).
                        ...yBase,
                        type: 'linear',
                        reverse: true,
                        min: -0.5,
                        max: rows.length - 0.5,
                        // Pin one tick per row at its integer position — a plain
                        // stepSize would land ticks on the half-integer bounds and
                        // the label callback (integer-indexed) would render nothing.
                        afterBuildTicks: function forestRowTicks(axis) {
                            axis.ticks = rows.map(function rowTick(_row, i) {
                                return { value: i }
                            })
                        },
                        ticks: {
                            ...yBase.ticks,
                            autoSkip: false,
                            callback: function forestRowTick(
                                value: number | string
                            ) {
                                const i =
                                    typeof value === 'number'
                                        ? value
                                        : Number(value)
                                return rows[i]?.label ?? ''
                            },
                        },
                    },
                },
            }
        },
        [
            theme,
            rows,
            bounds,
            xAxisLabel,
            valueFormatter,
            baseOptions,
            showTooltip,
            tooltip.plugin,
        ]
    )

    return (
        <ChartCard
            {...cardProps}
            legend={
                legendProps ? (
                    <ChartLegend {...legendProps} maxRows={legendMaxRows} />
                ) : null
            }
        >
            <Chart type="scatterWithErrorBars" data={data} options={options} />
            {showTooltip ? tooltip.node : null}
        </ChartCard>
    )
}
