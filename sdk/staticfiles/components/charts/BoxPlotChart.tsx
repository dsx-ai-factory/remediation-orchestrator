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
 * Box plot chart using @sgratzl/chartjs-chart-boxplot (see register-plugins).
 * Uses generic `<Chart type="boxplot">` — no named export exists. Y-axis
 * bounds computed explicitly because the plugin excludes outliers from
 * auto-scale (see charts/box-plot-chart.ts:211-230).
 */

import './register-plugins'
import './crosshair-plugin'
import { useCallback, useMemo, type ReactNode } from 'react'
import { Chart } from 'react-chartjs-2'
import type { ChartOptions, TooltipModel } from 'chart.js'
import { ChartCard } from './ChartCard'
import type { ChartCardProps } from './ChartCard'
import type { BoxInput } from './chart-types'
import { useChartTheme } from './useChartTheme'
import {
    getBaseOptions,
    themedYAxis,
    themedCategoryXAxis,
} from './chart-options'
import type { BaseChartOptions } from './chart-options'
import { useChartTooltip } from './chart-tooltip'

type BoxStats = Omit<BoxInput, 'label' | 'items'>

function formatValue(v: number, fmt?: (v: number) => string): string {
    if (!Number.isFinite(v)) return '—'
    return fmt ? fmt(v) : v.toFixed(2)
}

function renderBoxPlotTooltip(
    tooltip: TooltipModel<'boxplot'>,
    valueFormatter?: (v: number) => string
): ReactNode {
    const header = tooltip.title?.[0] || undefined
    const raw = tooltip.dataPoints[0]?.raw as Partial<BoxStats> | undefined
    const stats: BoxStats = {
        min: raw?.min ?? NaN,
        q1: raw?.q1 ?? NaN,
        median: raw?.median ?? NaN,
        q3: raw?.q3 ?? NaN,
        max: raw?.max ?? NaN,
        outliers: raw?.outliers,
    }
    function row(label: string, value: number): ReactNode {
        return (
            <span nve-text="body sm">
                {label}: <strong>{formatValue(value, valueFormatter)}</strong>
            </span>
        )
    }
    return (
        <div nve-layout="column gap:xs">
            {header ? <span nve-text="body sm medium">{header}</span> : null}
            {row('Max', stats.max)}
            {row('Q3', stats.q3)}
            {row('Median', stats.median)}
            {row('Q1', stats.q1)}
            {row('Min', stats.min)}
            {stats.outliers && stats.outliers.length > 0 ? (
                <span
                    nve-text="body sm"
                    style={{ color: 'var(--nve-sys-color-danger)' }}
                >
                    Outliers:{' '}
                    <strong>
                        {stats.outliers
                            .map((v) => {
                                return formatValue(v, valueFormatter)
                            })
                            .join(', ')}
                    </strong>
                </span>
            ) : null}
        </div>
    )
}

type BoxPlotChartProps = Omit<ChartCardProps, 'children' | 'legend'> & {
    inputs: BoxInput[]
    xAxisLabel?: string
    yAxisLabel?: string
    valueFormatter?: (value: number) => string
    baseOptions?: () => BaseChartOptions
    showTooltip?: boolean
}

export function BoxPlotChart({
    inputs,
    xAxisLabel,
    yAxisLabel,
    valueFormatter,
    baseOptions = getBaseOptions,
    showTooltip = true,
    ...cardProps
}: BoxPlotChartProps) {
    const theme = useChartTheme()
    const render = useCallback(
        (t: TooltipModel<'boxplot'>): ReactNode => {
            return renderBoxPlotTooltip(t, valueFormatter)
        },
        [valueFormatter]
    )
    const tooltip = useChartTooltip<'boxplot'>({
        theme,
        valueFormatter,
        render,
    })

    const data = useMemo(() => {
        const color = theme.brandColors[0]
        const outlier = theme.trendNegativeColor
        return {
            labels: inputs.map((input) => {
                return input.label
            }),
            datasets: [
                {
                    label: '',
                    data: inputs.map(({ label, ...box }) => {
                        return box
                    }),
                    backgroundColor: `color-mix(in srgb, ${color} 25%, transparent)`,
                    borderColor: color,
                    outlierBackgroundColor: outlier,
                    outlierBorderColor: outlier,
                    outlierRadius: 5,
                    outlierHitRadius: 8,
                    itemRadius: 3,
                    itemBackgroundColor: `color-mix(in srgb, ${color} 85%, transparent)`,
                    itemBorderColor: 'transparent',
                    itemHitRadius: 5,
                },
            ],
        }
    }, [inputs, theme])

    const bounds = useMemo(() => {
        if (inputs.length === 0) return null
        let lo = Infinity
        let hi = -Infinity
        function extend(v: number) {
            if (v < lo) lo = v
            if (v > hi) hi = v
        }
        for (const input of inputs) {
            extend(input.min)
            extend(input.q1)
            extend(input.median)
            extend(input.q3)
            extend(input.max)
            if (input.outliers) for (const v of input.outliers) extend(v)
            if (input.items) for (const v of input.items) extend(v)
        }
        const padding = (hi - lo) * 0.05 || 1
        return { min: lo - padding, max: hi + padding }
    }, [inputs])

    const options = useMemo<ChartOptions<'boxplot'>>(() => {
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
                x: themedCategoryXAxis(theme, { label: xAxisLabel }),
                y: {
                    ...themedYAxis(theme, {
                        label: yAxisLabel,
                        valueFormatter,
                    }),
                    min: bounds?.min,
                    max: bounds?.max,
                },
            },
        }
    }, [
        theme,
        bounds,
        xAxisLabel,
        yAxisLabel,
        valueFormatter,
        baseOptions,
        showTooltip,
        tooltip.plugin,
    ])

    return (
        <ChartCard {...cardProps}>
            <Chart type="boxplot" data={data} options={options} />
            {showTooltip ? tooltip.node : null}
        </ChartCard>
    )
}
