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
 * Chart.js helpers that operate on primitive inputs (dates, numbers) and
 * have no knowledge of any product domain. Callers supply their own policy
 * where one is needed (e.g., time-unit thresholds).
 */

import type { ChartTimeUnit } from './chart-types'

/**
 * Upper-bound duration (in ms) for each time-axis unit. A `undefined`
 * threshold means the caller does not want that unit considered. The
 * function walks shortest → longest; the first threshold the range fits
 * within wins. Ranges longer than every supplied threshold fall through
 * to `'month'`.
 */
export type TimeUnitThresholds = {
    hour?: number
    day?: number
    week?: number
}

export function chartTimeUnit(
    from: Date,
    to: Date,
    thresholds: TimeUnitThresholds
): ChartTimeUnit {
    const ms = to.getTime() - from.getTime()
    if (thresholds.hour !== undefined && ms <= thresholds.hour) return 'hour'
    if (thresholds.day !== undefined && ms <= thresholds.day) return 'day'
    if (thresholds.week !== undefined && ms <= thresholds.week) return 'week'
    return 'month'
}

/**
 * Axis and bin-edge formatter: compact locale-formatted for large
 * magnitudes, fixed precision near 1, higher precision for near-zero values.
 */
export function formatBound(value: number): string {
    if (value === 0) return '0'
    if (Math.abs(value) >= 1000) {
        return value.toLocaleString(undefined, { maximumFractionDigits: 2 })
    }
    if (Math.abs(value) >= 1) return value.toFixed(3)
    return value.toPrecision(4)
}

type TickFormatters = {
    date: Intl.DateTimeFormat
    monthYear: Intl.DateTimeFormat
    time: Intl.DateTimeFormat
}

const tickFormatterCache = new Map<string, TickFormatters>()

function getTickFormatters(timezone: string): TickFormatters {
    let set = tickFormatterCache.get(timezone)
    if (!set) {
        set = {
            date: new Intl.DateTimeFormat('en-US', {
                month: 'short',
                day: 'numeric',
                timeZone: timezone,
            }),
            monthYear: new Intl.DateTimeFormat('en-US', {
                month: 'short',
                year: 'numeric',
                timeZone: timezone,
            }),
            time: new Intl.DateTimeFormat('en-US', {
                hour: '2-digit',
                minute: '2-digit',
                hour12: false,
                timeZone: timezone,
            }),
        }
        tickFormatterCache.set(timezone, set)
    }
    return set
}

/**
 * Chart.js renders time-scale ticks in browser-local time via static
 * format strings. This callback exists for the two needs that can't
 * express: (1) render in an operator-chosen timezone, (2) keep the day
 * boundary visible at hour granularity even when Chart.js auto-skips the
 * midnight tick.
 *
 * For `timeUnit === 'hour'` we return `[time, date?]`. Every tick is
 * two lines (so single- and multi-line ticks stay vertically aligned).
 * The date line is populated only on the first tick and at each day
 * change — Grafana-style — leaving most ticks with a trailing blank.
 */
export function formatTimeAxisTick(
    value: number | string,
    timeUnit: ChartTimeUnit,
    timezone: string,
    prevValue?: number | string
): string | string[] {
    const date = new Date(value)
    const fmt = getTickFormatters(timezone)
    if (timeUnit === 'day' || timeUnit === 'week') return fmt.date.format(date)
    if (timeUnit === 'month') return fmt.monthYear.format(date)
    const time = fmt.time.format(date)
    const dayChanged =
        prevValue === undefined ||
        fmt.date.format(new Date(prevValue)) !== fmt.date.format(date)
    return [time, dayChanged ? fmt.date.format(date) : '']
}

/**
 * Format a raw x value as a tooltip header. Used by chart components in
 * `options.plugins.tooltip.callbacks.title`. Adapts format to the x-axis
 * fidelity:
 *   - `xAxisIntervalMs` set: bucketed range (e.g. "Apr 8, 14:30 – 15:30")
 *   - `timeUnit === 'month'`: "Apr 2026"
 *   - `timeUnit === 'week'`: "Week of Apr 6, 2026"
 *   - `timeUnit === 'day'`: "Wed, Apr 8, 2026"
 *   - `timeUnit === 'hour'` (or undefined): "Wed, Apr 8, 2026, 14:30"
 */
export function formatXLabel(
    rawX: number | Date | string,
    timezone: string,
    timeUnit?: ChartTimeUnit,
    xAxisIntervalMs?: number
): string {
    if (typeof rawX === 'string') return rawX
    const date = rawX instanceof Date ? rawX : new Date(rawX)
    if (!Number.isFinite(date.getTime())) return String(rawX)

    if (xAxisIntervalMs) {
        const end = new Date(date.getTime() + xAxisIntervalMs)
        const fmt: Intl.DateTimeFormatOptions = {
            month: 'short',
            day: 'numeric',
            year: 'numeric',
            hour: '2-digit',
            minute: '2-digit',
            hour12: false,
            timeZone: timezone,
        }
        return `${date.toLocaleString('en-US', fmt)} – ${end.toLocaleString('en-US', fmt)}`
    }

    if (timeUnit === 'month') {
        return date.toLocaleString('en-US', {
            month: 'short',
            year: 'numeric',
            timeZone: timezone,
        })
    }

    if (timeUnit === 'week') {
        return `Week of ${date.toLocaleString('en-US', {
            month: 'short',
            day: 'numeric',
            year: 'numeric',
            timeZone: timezone,
        })}`
    }

    const includeTime = timeUnit === undefined || timeUnit === 'hour'
    return date.toLocaleString('en-US', {
        weekday: 'short',
        month: 'short',
        day: 'numeric',
        year: 'numeric',
        ...(includeTime
            ? { hour: '2-digit', minute: '2-digit', hour12: false }
            : {}),
        timeZone: timezone,
    })
}
