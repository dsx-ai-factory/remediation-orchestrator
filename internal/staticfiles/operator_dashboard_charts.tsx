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
import { LineChart } from './components/charts/LineChart'
import {
    ActiveWorkflowsChart,
    type WorkflowScriptPoint,
    type WorkflowNamePoint,
} from './ActiveWorkflowsChart'
import type {
    LineDataset,
    ChartTimeUnit,
} from './components/charts/chart-types'

// Switch from hour ticks to day ticks once the range exceeds 26h. At ≤24h
// we want HH:MM labels; for multi-day ranges Chart.js's autoSkip thins
// hourly ticks aggressively and drops the midnight tick, so the day
// boundary disappears from the axis. Day-unit ticks render each visible
// tick as a date label directly.
const HOUR_UNIT_MAX_MS = 26 * 60 * 60 * 1000

type SeriesPayload<P> = {
    from: string
    to: string
    bucket_ms?: number
    points: P[]
}

type ChartConfig<P> = {
    mountId: string
    dataId: string
    title: string
    yAxisLabel: string
    datasetLabel: string
    // extractY returns undefined to skip the point (renders a gap).
    extractY: (point: P) => number | undefined
    formatY: (value: number) => string
    // When set, an info icon next to the title triggers a shared tooltip.
    // The id must match the one registered via window.maestro.useSharedTooltip
    // in operator_dashboard.html.
    infoTooltip?: { id: string; content: string }
}

function readEmbeddedSeries<P>(dataId: string): SeriesPayload<P> | null {
    const el = document.getElementById(dataId)
    if (!el?.textContent?.trim()) return null
    try {
        const parsed = JSON.parse(el.textContent) as Partial<SeriesPayload<P>>
        if (
            typeof parsed?.from !== 'string' ||
            typeof parsed.to !== 'string' ||
            !Array.isArray(parsed.points)
        ) {
            return null
        }
        return parsed as SeriesPayload<P>
    } catch {
        return null
    }
}

function renderSeriesChart<P extends { bucket_start: string }>(
    config: ChartConfig<P>
): void {
    const headerContent = config.infoTooltip ? (
        <nve-icon-button
            interestfor={config.infoTooltip.id}
            container="flat"
            icon-name="information-circle-stroke"
            size="sm"
            data-tooltip-content={config.infoTooltip.content}
            aria-label={`About ${config.title}`}
        />
    ) : undefined

    function ChartComponent() {
        const payload = readEmbeddedSeries<P>(config.dataId)
        if (!payload) {
            return (
                <LineChart
                    title={config.title}
                    state={{ status: 'error', message: 'Missing series data' }}
                    datasets={[]}
                    timeRange={{ from: new Date(), to: new Date() }}
                    timeUnit="hour"
                    headerContent={headerContent}
                />
            )
        }

        const from = new Date(payload.from)
        const to = new Date(payload.to)
        const timeUnit: ChartTimeUnit =
            to.getTime() - from.getTime() <= HOUR_UNIT_MAX_MS ? 'hour' : 'day'

        const data: { x: Date; y: number }[] = []
        for (const point of payload.points) {
            const y = config.extractY(point)
            if (typeof y === 'number') {
                data.push({ x: new Date(point.bucket_start), y })
            }
        }

        const datasets: LineDataset[] = [
            {
                label: config.datasetLabel,
                data,
            },
        ]

        return (
            <LineChart
                title={config.title}
                state={
                    data.length === 0
                        ? { status: 'no-data' }
                        : { status: 'data' }
                }
                datasets={datasets}
                timeRange={{ from, to }}
                timeUnit={timeUnit}
                xAxisIntervalMs={payload.bucket_ms}
                yAxisLabel={config.yAxisLabel}
                valueFormatter={config.formatY}
                beginAtZero
                showLegend={false}
                headerContent={headerContent}
            />
        )
    }

    const container = document.getElementById(config.mountId)
    if (!container) {
        throw new Error(
            `#${config.mountId} not found — is this script loaded on the wrong page?`
        )
    }
    const root = createRoot(container)
    root.render(
        <div style={{ width: '100%' }}>
            <ChartComponent />
        </div>
    )
}

// Render seconds as the most readable unit, picked by magnitude:
//   < 60s   → "12s"
//   < 1h    → "9m"
//   < 1d    → "3.5h"
//   ≥ 1d    → "2.1d"
// Values are mean repair durations, so single-unit rounding is sufficient
// — no need for compound forms like "1h 23m".
function formatDuration(seconds: number): string {
    if (seconds < 60) return `${seconds.toFixed(0)}s`
    const minutes = seconds / 60
    if (minutes < 60) return `${minutes.toFixed(0)}m`
    const hours = minutes / 60
    if (hours < 24) return `${hours.toFixed(1)}h`
    return `${(hours / 24).toFixed(1)}d`
}

type NodeRoutedPoint = { bucket_start: string; percentage?: number }
type MTTRPoint = {
    bucket_start: string
    mean_seconds?: number
    repair_count: number
}
type WorkflowTimeSeriesPoint = {
    bucket_start: string
    started_count: number
    completed_count: number
    others_count: number
}

function mountActiveWorkflowsChart(): void {
    const scriptEl = document.getElementById('workflow-script-data')
    const functionEl = document.getElementById('workflow-name-data')
    const scriptData: WorkflowScriptPoint[] =
        (JSON.parse(scriptEl?.textContent ?? 'null') as
            WorkflowScriptPoint[] | null) ?? []
    const workflowData: WorkflowNamePoint[] =
        (JSON.parse(functionEl?.textContent ?? 'null') as
            WorkflowNamePoint[] | null) ?? []
    const container = document.getElementById('active-workflows-chart-root')
    if (!container) return
    createRoot(container).render(
        <ActiveWorkflowsChart
            scriptData={scriptData}
            workflowData={workflowData}
        />
    )
}

function mountWorkflowTimeSeriesChart(): void {
    const el = document.getElementById('workflow-timeseries-data')
    const payload = el?.textContent?.trim()
        ? readEmbeddedSeries<WorkflowTimeSeriesPoint>(
              'workflow-timeseries-data'
          )
        : null

    const container = document.getElementById('workflow-timeseries-chart-root')
    if (!container) return

    const from = payload ? new Date(payload.from) : new Date()
    const to = payload ? new Date(payload.to) : new Date()
    const timeUnit: ChartTimeUnit =
        to.getTime() - from.getTime() <= HOUR_UNIT_MAX_MS ? 'hour' : 'day'

    const started: { x: Date; y: number }[] = []
    const completed: { x: Date; y: number }[] = []
    const others: { x: Date; y: number }[] = []
    for (const point of payload?.points ?? []) {
        const t = new Date(point.bucket_start)
        started.push({ x: t, y: point.started_count })
        completed.push({ x: t, y: point.completed_count })
        others.push({ x: t, y: point.others_count })
    }

    const datasets: LineDataset[] = [
        { label: 'Started', data: started },
        { label: 'Completed', data: completed },
        { label: 'Others', data: others },
    ]

    createRoot(container).render(
        <div style={{ width: '100%', height: '100%' }}>
            <LineChart
                title="Workflows Over Time"
                state={
                    started.length > 0
                        ? { status: 'data' }
                        : { status: 'no-data' }
                }
                datasets={datasets}
                timeRange={{ from, to }}
                timeUnit={timeUnit}
                xAxisIntervalMs={payload?.bucket_ms}
                yAxisLabel="count"
                valueFormatter={function formatCount(v: number) {
                    return String(Math.round(v))
                }}
                beginAtZero
                showLegend
                fillHeight
            />
        </div>
    )
}

function mountCharts(): void {
    mountActiveWorkflowsChart()
    mountWorkflowTimeSeriesChart()
    renderSeriesChart<NodeRoutedPoint>({
        mountId: 'node-routed-line-chart-root',
        dataId: 'node-routed-line-chart-data',
        title: 'Nodes Routed Over Time',
        yAxisLabel: '% routed',
        datasetLabel: 'Routed %',
        extractY: function extractNodeRoutedY(point) {
            return point.percentage
        },
        formatY: function formatPercent(value) {
            return `${value.toFixed(1)}%`
        },
    })

    renderSeriesChart<MTTRPoint>({
        mountId: 'mttr-line-chart-root',
        dataId: 'mttr-line-chart-data',
        title: 'Mean Time To Repair',
        yAxisLabel: 'hours',
        datasetLabel: 'Mean repair time',
        extractY: function extractMTTRY(point) {
            return point.mean_seconds === undefined
                ? undefined
                : point.mean_seconds / 3600
        },
        formatY: function formatHours(hours) {
            return formatDuration(hours * 3600)
        },
        infoTooltip: {
            id: 'mttr-line-chart-info',
            content:
                'Average automation duration across breakfix cycles that completed without engineer, operator, or provider involvement. Cycles with any human handoff are excluded.',
        },
    })
}

if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', mountCharts)
} else {
    mountCharts()
}
