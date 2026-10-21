// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { createRoot } from 'react-dom/client'
import { LineChart } from '../components/charts/LineChart'
import type { LineDataset } from '../components/charts/chart-types'
import { chartTimeUnit } from '../components/charts/chart-utils'

// Day ticks up to ~3 months, then weeks, then months. A bring-up runs for
// weeks, so day labels stay legible far longer here than on the live
// operational charts.
const DAY_UNIT_MAX_MS = 92 * 24 * 60 * 60 * 1000
const WEEK_UNIT_MAX_MS = 366 * 24 * 60 * 60 * 1000

// The card sizes itself around the canvas, so the canvas height is what sets
// the card height. fillHeight would stretch only the card and leave the plot
// floating in dead space.
const CHART_HEIGHT_PX = 420

type BurnupPoint = {
    date: string
    available: number
    completed: number
}

type BurnupSeries = {
    points: BurnupPoint[]
    in_progress: number
    total_known: number
}

export type BurnupChartOptions = {
    mountId: string
    dataId: string
    title: string
    availableLabel: string
    completeLabel: string
    yAxisLabel: string
}

// A missing or unparseable payload is a server-side bug, not an empty chart.
// Throwing surfaces it; rendering "no data" would hide it behind a plausible
// looking blank chart.
function readSeries(dataId: string): BurnupSeries {
    const node = document.getElementById(dataId)
    if (!node?.textContent) {
        throw new Error(
            `#${dataId} not found or empty — is this script loaded on the wrong page?`
        )
    }
    return JSON.parse(node.textContent) as BurnupSeries
}

function toDatasets(
    points: BurnupPoint[],
    availableLabel: string,
    completeLabel: string
): LineDataset[] {
    return [
        {
            label: availableLabel,
            data: points.map(function toAvailable(point) {
                return { x: new Date(point.date), y: point.available }
            }),
        },
        {
            label: completeLabel,
            data: points.map(function toCompleted(point) {
                return { x: new Date(point.date), y: point.completed }
            }),
        },
    ]
}

// mountBurnupChart renders the burnup line chart shared by Domains Burnup and
// Nodes Burnup (screen_test_domains_burnup.tsx, screen_test_nodes_burnup.tsx).
// The two pages differ only in which entity a row counts, so everything
// downstream of the series payload — chart shape, stepped line, axis
// formatting — lives here once instead of drifting between two copies.
export function mountBurnupChart(options: BurnupChartOptions): void {
    const mount = document.getElementById(options.mountId)
    if (!mount) {
        throw new Error(
            `#${options.mountId} not found — is this script loaded on the wrong page?`
        )
    }

    const points = readSeries(options.dataId).points
    const datasets = toDatasets(
        points,
        options.availableLabel,
        options.completeLabel
    )

    // A fleet with no census history yet is a legitimately empty chart, unlike
    // a missing payload, so an empty points array renders the no-data state.
    const from = points.length ? new Date(points[0].date) : new Date()
    const to = points.length
        ? new Date(points[points.length - 1].date)
        : new Date()

    createRoot(mount).render(
        <LineChart
            title={options.title}
            state={points.length ? { status: 'data' } : { status: 'no-data' }}
            datasets={datasets}
            timeRange={{ from, to }}
            timeUnit={chartTimeUnit(from, to, {
                day: DAY_UNIT_MAX_MS,
                week: WEEK_UNIT_MAX_MS,
            })}
            yAxisLabel={options.yAxisLabel}
            valueFormatter={function formatBurnupValue(value: number) {
                return String(Math.round(value))
            }}
            beginAtZero
            showLegend
            stepped="after"
            height={CHART_HEIGHT_PX}
        />
    )
}
