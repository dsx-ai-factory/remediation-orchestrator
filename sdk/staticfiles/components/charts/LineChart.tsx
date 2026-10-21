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
 * Line chart on react-chartjs-2 inside a ChartCard. Caller supplies
 * `timeUnit` (compute via chartTimeUnit from chart-utils).
 */

import { useCallback, useMemo } from 'react'
import { Line } from 'react-chartjs-2'
import {
    Chart as ChartJS,
    LineController,
    LineElement,
    PointElement,
    LinearScale,
    TimeScale,
    Tooltip,
    Filler,
    type ChartOptions,
} from 'chart.js'
import { ChartCard } from './ChartCard'
import type { ChartCardProps } from './ChartCard'
import type { LineDataset, ChartTimeUnit, ReferenceBand } from './chart-types'
import { useChartTheme } from './useChartTheme'
import { getBaseOptions, themedYAxis, themedTimeXAxis } from './chart-options'
import type { BaseChartOptions } from './chart-options'
import { ChartLegend } from './ChartLegend'
import { useChartLegend } from './useChartLegend'
import './crosshair-plugin'
import './reference-band-plugin'
import './register-date-adapter'
import { useChartTooltip } from './chart-tooltip'
import { formatXLabel } from './chart-utils'

ChartJS.register(
    LineController,
    LineElement,
    PointElement,
    LinearScale,
    TimeScale,
    Tooltip,
    Filler
)

type LineChartProps = Omit<ChartCardProps, 'children' | 'legend'> & {
    datasets: LineDataset[]
    /** Time-axis bounds. Omit to let Chart.js auto-scale to data extents. */
    timeRange?: { from: Date; to: Date }
    timeUnit: ChartTimeUnit
    xAxisLabel?: string
    yAxisLabel?: string
    valueFormatter?: (value: number) => string
    xAxisIntervalMs?: number
    beginAtZero?: boolean
    baseOptions?: () => BaseChartOptions
    showLegend?: boolean
    legendMaxRows?: number
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
    showTooltip?: boolean
    referenceBand?: ReferenceBand
    /**
     * Chart.js bezier curve tension between points, 0 (straight lines) to 1.
     * Defaults to 0.4. Use 0 for series where a curve would imply values
     * that were never observed between points, e.g. cumulative counts.
     */
    tension?: number
    /**
     * Chart.js stepped-line mode. Draws right-angle steps instead of a
     * straight or curved segment between points. Mutually exclusive with
     * `tension`, which Chart.js ignores when `stepped` is set.
     */
    stepped?: boolean | 'before' | 'after' | 'middle'
}

export function LineChart({
    datasets,
    timeRange,
    timeUnit,
    xAxisLabel,
    yAxisLabel,
    valueFormatter,
    xAxisIntervalMs,
    beginAtZero,
    baseOptions = getBaseOptions,
    showLegend = true,
    legendMaxRows,
    onVisibleDatasetsChange,
    showTooltip = true,
    referenceBand,
    tension = 0.4,
    stepped = false,
    ...cardProps
}: LineChartProps) {
    const theme = useChartTheme()
    const { hidden, legendProps } = useChartLegend({
        datasets,
        showLegend,
        onVisibleDatasetsChange,
    })

    const formatTitle = useCallback(
        (rawX: unknown): string => {
            return formatXLabel(
                rawX as number | Date | string,
                theme.timezone,
                timeUnit,
                xAxisIntervalMs
            )
        },
        [theme.timezone, timeUnit, xAxisIntervalMs]
    )

    const bandLines = useMemo(() => {
        const lines = [referenceBand?.label, referenceBand?.subLabel].filter(
            (line): line is string => Boolean(line)
        )
        return lines.length > 0 ? lines : undefined
    }, [referenceBand])

    const tooltip = useChartTooltip<'line'>({
        theme,
        valueFormatter,
        formatTitle,
        extraLines: bandLines,
    })

    const data = useMemo(() => {
        return {
            datasets: datasets.map((ds, i) => {
                const color = theme.brandColors[i % theme.brandColors.length]
                return {
                    ...ds,
                    borderColor: color,
                    backgroundColor: color,
                    hidden: hidden.has(i),
                    borderWidth: 2,
                    tension,
                    stepped,
                    pointRadius: 0,
                    pointHoverRadius: 0,
                }
            }),
        }
    }, [datasets, theme, hidden, tension, stepped])

    const options = useMemo<ChartOptions<'line'>>(() => {
        const base = baseOptions()
        return {
            ...base,
            interaction: { mode: 'index', intersect: false },
            plugins: {
                ...base.plugins,
                ...(showTooltip
                    ? { crosshair: { theme }, ...tooltip.plugin }
                    : {}),
                ...(referenceBand
                    ? { referenceBand: { theme, band: referenceBand } }
                    : {}),
            },
            scales: {
                x: themedTimeXAxis(theme, timeRange, timeUnit, {
                    label: xAxisLabel,
                }),
                y: themedYAxis(theme, {
                    label: yAxisLabel,
                    valueFormatter,
                    beginAtZero,
                    suggestedMin: referenceBand?.min,
                    suggestedMax: referenceBand?.max,
                }),
            },
        }
    }, [
        theme,
        timeRange,
        timeUnit,
        xAxisLabel,
        yAxisLabel,
        valueFormatter,
        beginAtZero,
        baseOptions,
        showTooltip,
        tooltip.plugin,
        referenceBand,
    ])

    return (
        <ChartCard
            {...cardProps}
            legend={
                legendProps ? (
                    <ChartLegend {...legendProps} maxRows={legendMaxRows} />
                ) : null
            }
        >
            <Line data={data} options={options} />
            {showTooltip ? tooltip.node : null}
        </ChartCard>
    )
}
