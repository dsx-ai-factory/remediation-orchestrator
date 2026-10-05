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
 * Chart.js options helpers shared across the React chart components.
 * Centralizes theme application and legend/tooltip defaults so the four
 * chart files remain small and consistent. Future React chart consumers
 * (agent, slurm, history when they migrate) use these same helpers.
 *
 * `getBaseOptions` is passed as an optional prop (`baseOptions`) on each
 * chart component; the component calls it to produce the non-themed base.
 * Consumers override by supplying their own thunk — see the file-level
 * comment on each chart component. Note the React gotcha: an inline
 * arrow `baseOptions={() => ({...})}` creates a new reference every
 * render, which invalidates the options `useMemo`. Use `useCallback`
 * or a module-scope function to keep the reference stable.
 */

import type { ChartTheme } from './useChartTheme'
import type { ChartTimeUnit } from './chart-types'
import { formatTimeAxisTick } from './chart-utils'

export type BaseChartOptions = {
    responsive?: boolean
    maintainAspectRatio?: boolean
    plugins?: {
        legend?: { display?: boolean }
        tooltip?: { enabled?: boolean }
    }
}

export function getBaseOptions(): BaseChartOptions {
    return {
        responsive: true,
        maintainAspectRatio: false,
        plugins: {
            legend: { display: false },
            tooltip: { enabled: false },
        },
    }
}

export type YAxisOptions = {
    label?: string
    valueFormatter?: (value: number) => string
    beginAtZero?: boolean
    stacked?: boolean
    /**
     * Widen the axis floor to at least this value without cropping data —
     * Chart.js otherwise scales to data extents only, hiding overlays
     * (e.g. a reference band) that extend past the data range.
     */
    suggestedMin?: number
    /** Widen the axis ceiling; see suggestedMin. */
    suggestedMax?: number
}

export type XAxisOptions = {
    label?: string
    stacked?: boolean
}

function axisTitle(theme: ChartTheme, label: string | undefined) {
    if (!label) return undefined
    return {
        display: true,
        text: label,
        color: theme.textColor,
        font: { family: theme.fontFamily },
    }
}

export function themedYAxis(theme: ChartTheme, opts: YAxisOptions = {}) {
    const {
        label,
        valueFormatter,
        beginAtZero,
        stacked,
        suggestedMin,
        suggestedMax,
    } = opts
    return {
        ticks: {
            color: theme.textColor,
            font: { family: theme.fontFamily },
            ...(valueFormatter
                ? {
                      callback: function callbackYTick(value: number | string) {
                          const n =
                              typeof value === 'number' ? value : Number(value)
                          return valueFormatter(n)
                      },
                  }
                : {}),
        },
        grid: { color: theme.borderColor },
        border: { color: theme.borderColor },
        title: axisTitle(theme, label),
        ...(beginAtZero !== undefined ? { beginAtZero } : {}),
        ...(stacked !== undefined ? { stacked } : {}),
        ...(suggestedMin !== undefined ? { suggestedMin } : {}),
        ...(suggestedMax !== undefined ? { suggestedMax } : {}),
    }
}

function themedXAxisBase(theme: ChartTheme) {
    return {
        ticks: {
            color: theme.textColor,
            font: { family: theme.fontFamily },
        },
        grid: {
            color: theme.borderColor,
            drawOnChartArea: false,
            drawTicks: true,
            tickLength: 4,
            tickColor: theme.textColor,
        },
        border: { color: theme.textColor },
    }
}

export function themedCategoryXAxis(
    theme: ChartTheme,
    opts: XAxisOptions = {}
) {
    const { label, stacked } = opts
    return {
        type: 'category' as const,
        ...themedXAxisBase(theme),
        title: axisTitle(theme, label),
        ...(stacked !== undefined ? { stacked } : {}),
    }
}

export function themedTimeXAxis(
    theme: ChartTheme,
    timeRange: { from: Date; to: Date } | undefined,
    timeUnit: ChartTimeUnit,
    opts: XAxisOptions = {}
) {
    let bounds: { min: number; max: number } | undefined
    if (timeRange) {
        const min = timeRange.from.getTime()
        const max = timeRange.to.getTime()
        if (!Number.isFinite(min) || !Number.isFinite(max)) {
            throw new Error(
                `themedTimeXAxis: invalid timeRange: ${timeRange.from.toString()} → ${timeRange.to.toString()}`
            )
        }
        bounds = { min, max }
    }
    const { label, stacked } = opts
    const base = themedXAxisBase(theme)
    return {
        type: 'time' as const,
        time: { unit: timeUnit },
        ...bounds,
        ...base,
        ticks: {
            ...base.ticks,
            source: 'auto' as const,
            autoSkip: true,
            autoSkipPadding: 16,
            maxRotation: 0,
            minRotation: 0,
            padding: 4,
            callback: function callbackFormatTick(
                value: number | string,
                index: number,
                ticks: { value: number }[]
            ) {
                const prev = index > 0 ? ticks[index - 1].value : undefined
                return formatTimeAxisTick(value, timeUnit, theme.timezone, prev)
            },
        },
        title: axisTitle(theme, label),
        ...(stacked !== undefined ? { stacked } : {}),
    }
}
