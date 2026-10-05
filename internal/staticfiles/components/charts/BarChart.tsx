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
 * Bar chart on react-chartjs-2 inside a ChartCard. X-axis is categorical —
 * use for histograms or per-category counts.
 */

import { useMemo } from 'react'
import { Bar } from 'react-chartjs-2'
import type { ChartOptions } from 'chart.js'
import { ChartCard } from './ChartCard'
import type { ChartCardProps } from './ChartCard'
import type { BarDataset } from './chart-types'
import { useChartTheme } from './useChartTheme'
import {
    getBaseOptions,
    themedYAxis,
    themedCategoryXAxis,
} from './chart-options'
import type { BaseChartOptions } from './chart-options'
import { ChartLegend } from './ChartLegend'
import { useChartLegend } from './useChartLegend'
import './crosshair-plugin'
import { useChartTooltip } from './chart-tooltip'

type BarChartProps = Omit<ChartCardProps, 'children' | 'legend'> & {
    datasets: BarDataset[]
    xAxisLabel?: string
    yAxisLabel?: string
    valueFormatter?: (value: number) => string
    beginAtZero?: boolean
    stacked?: boolean
    baseOptions?: () => BaseChartOptions
    showLegend?: boolean
    legendMaxRows?: number
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
    showTooltip?: boolean
}

export function BarChart({
    datasets,
    xAxisLabel,
    yAxisLabel,
    valueFormatter,
    beginAtZero,
    stacked,
    baseOptions = getBaseOptions,
    showLegend = true,
    legendMaxRows,
    onVisibleDatasetsChange,
    showTooltip = true,
    ...cardProps
}: BarChartProps) {
    const theme = useChartTheme()
    const { hidden, legendProps } = useChartLegend({
        datasets,
        showLegend,
        onVisibleDatasetsChange,
    })

    const tooltip = useChartTooltip<'bar'>({
        theme,
        valueFormatter,
    })

    const data = useMemo(() => {
        const seen = new Set<string>()
        const labels: string[] = []
        for (const ds of datasets) {
            for (const pt of ds.data) {
                if (!seen.has(pt.x)) {
                    seen.add(pt.x)
                    labels.push(pt.x)
                }
            }
        }
        return {
            labels,
            datasets: datasets.map((ds, i) => {
                const color = theme.brandColors[i % theme.brandColors.length]
                return {
                    ...ds,
                    backgroundColor: color,
                    borderColor: color,
                    hidden: hidden.has(i),
                    borderWidth: 1,
                    borderRadius: 2,
                }
            }),
        }
    }, [datasets, theme, hidden])

    const options = useMemo<ChartOptions<'bar'>>(() => {
        const base = baseOptions()
        return {
            ...base,
            interaction: { mode: 'index', intersect: false },
            plugins: {
                ...base.plugins,
                ...(showTooltip
                    ? { crosshair: { theme }, ...tooltip.plugin }
                    : {}),
            },
            scales: {
                x: themedCategoryXAxis(theme, {
                    label: xAxisLabel,
                    stacked,
                }),
                y: themedYAxis(theme, {
                    label: yAxisLabel,
                    valueFormatter,
                    beginAtZero,
                    stacked,
                }),
            },
        }
    }, [
        theme,
        xAxisLabel,
        yAxisLabel,
        valueFormatter,
        beginAtZero,
        stacked,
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
            <Bar data={data} options={options} />
            {showTooltip ? tooltip.node : null}
        </ChartCard>
    )
}
