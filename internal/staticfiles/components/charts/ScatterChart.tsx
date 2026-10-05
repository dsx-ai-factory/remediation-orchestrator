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
 * Scatter chart on react-chartjs-2 inside a ChartCard. Accepts Chart.js
 * dataset shapes directly; callers adapt their own wire types.
 */

import { useCallback, useMemo } from 'react'
import { Scatter } from 'react-chartjs-2'
import type { ChartOptions } from 'chart.js'
import { ChartCard } from './ChartCard'
import type { ChartCardProps } from './ChartCard'
import type { ScatterDataset, ChartTimeUnit } from './chart-types'
import { useChartTheme } from './useChartTheme'
import { getBaseOptions, themedYAxis, themedTimeXAxis } from './chart-options'
import type { BaseChartOptions } from './chart-options'
import { ChartLegend } from './ChartLegend'
import { useChartLegend } from './useChartLegend'
import './crosshair-plugin'
import { useChartTooltip } from './chart-tooltip'
import { formatXLabel } from './chart-utils'

type ScatterChartProps = Omit<ChartCardProps, 'children' | 'legend'> & {
    datasets: ScatterDataset[]
    /** Time-axis bounds. Omit to let Chart.js auto-scale to data extents. */
    timeRange?: { from: Date; to: Date }
    timeUnit: ChartTimeUnit
    xAxisLabel?: string
    yAxisLabel?: string
    valueFormatter?: (value: number) => string
    beginAtZero?: boolean
    baseOptions?: () => BaseChartOptions
    showLegend?: boolean
    legendMaxRows?: number
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
    showTooltip?: boolean
}

export function ScatterChart({
    datasets,
    timeRange,
    timeUnit,
    xAxisLabel,
    yAxisLabel,
    valueFormatter,
    beginAtZero,
    baseOptions = getBaseOptions,
    showLegend = true,
    legendMaxRows,
    onVisibleDatasetsChange,
    showTooltip = true,
    ...cardProps
}: ScatterChartProps) {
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
                timeUnit
            )
        },
        [theme.timezone, timeUnit]
    )

    const tooltip = useChartTooltip<'scatter'>({
        theme,
        valueFormatter,
        formatTitle,
    })

    const data = useMemo(() => {
        return {
            datasets: datasets.map((ds, i) => {
                const color = theme.brandColors[i % theme.brandColors.length]
                return {
                    ...ds,
                    backgroundColor: color,
                    hidden: hidden.has(i),
                    pointRadius: 3,
                    pointHoverRadius: 6,
                }
            }),
        }
    }, [datasets, theme, hidden])

    const options = useMemo<ChartOptions<'scatter'>>(() => {
        const base = baseOptions()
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
                x: themedTimeXAxis(theme, timeRange, timeUnit, {
                    label: xAxisLabel,
                }),
                y: themedYAxis(theme, {
                    label: yAxisLabel,
                    valueFormatter,
                    beginAtZero,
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
            <Scatter data={data} options={options} />
            {showTooltip ? tooltip.node : null}
        </ChartCard>
    )
}
