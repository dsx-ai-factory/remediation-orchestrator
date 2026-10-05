// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Entrypoint for every gauge on /dashboards/operator. Each mountPctGauge call
// is a no-op when its mount <div> isn't present on the page, so the bundle is
// safe to load on any page that includes a subset of these gauges.
import { mountPctGauge } from './pct_gauge.js'

type NodeRoutedResponse = {
    routed_count: number
    error_count: number
    no_decision_count: number
}

mountPctGauge({
    mountId: 'nodes-routed-gauge-root',
    dataId: 'nodes-routed-gauge-data',
    height: 250,
    title: 'Nodes Routed',
    infoTooltip:
        'Percentage of nodes routed by automation over all routing outcomes (routed, error, or no decision).',
    filledLabel: 'Nodes Routed',
    remainderLabel: 'Not Routed',
    noDataMessage: 'No routing decisions in the current window.',
    thresholds: [
        { upTo: 90, color: '#d6342f' },
        { upTo: 95, color: '#f4a623' },
    ],
    fallbackColor: '#3aa64a',
    remainderColor: '#e0e0e0',
    pickRatio: function pickNodeRouted(raw: unknown) {
        const d = raw as Partial<NodeRoutedResponse>
        if (
            typeof d?.routed_count !== 'number' ||
            typeof d.error_count !== 'number' ||
            typeof d.no_decision_count !== 'number'
        ) {
            return null
        }
        return {
            num: d.routed_count,
            denom: d.routed_count + d.error_count + d.no_decision_count,
        }
    },
})

// Both host-determination gauges (cluster health + nodes in automation) read
// from the same DashboardMetrics payload — the operational-hosts denominator
// is identical for both, and one server-side pass computes everything.
type DashboardMetricsResponse = {
    operational_count: number
    healthy_count: number
    automation_count: number
}

function readDashboardMetrics(raw: unknown): DashboardMetricsResponse | null {
    const d = raw as Partial<DashboardMetricsResponse>
    if (
        typeof d?.operational_count !== 'number' ||
        typeof d.healthy_count !== 'number' ||
        typeof d.automation_count !== 'number'
    ) {
        return null
    }
    return d as DashboardMetricsResponse
}

mountPctGauge({
    mountId: 'cluster-health-gauge-root',
    dataId: 'dashboard-metrics-data',
    title: 'Cluster Health Index',
    infoTooltip: 'Percentage of hosts in HEALTHY state over OPERATIONAL hosts.',
    filledLabel: 'Healthy',
    remainderLabel: 'Unhealthy',
    noDataMessage: 'No hosts available to compute the cluster health index.',
    thresholds: [
        { upTo: 90, color: '#d6342f' },
        { upTo: 95, color: '#f4a623' },
    ],
    fallbackColor: '#3aa64a',
    remainderColor: '#e0e0e0',
    pickRatio: function pickClusterHealth(raw: unknown) {
        const m = readDashboardMetrics(raw)
        if (m === null) return null
        return { num: m.healthy_count, denom: m.operational_count }
    },
})

// Lower is healthier — automation-bound hosts are nodes tied up in break/fix
// work — so reds/yellows are listed before the green fallback.
mountPctGauge({
    mountId: 'nodes-in-automation-gauge-root',
    dataId: 'dashboard-metrics-data',
    title: 'Nodes In Automation',
    infoTooltip:
        'Percentage of hosts assigned to break/fix automation over OPERATIONAL hosts.',
    filledLabel: 'In Automation',
    remainderLabel: 'Not In Automation',
    noDataMessage: 'No hosts available to compute nodes in automation.',
    thresholds: [
        { upTo: 2, color: '#3aa64a' },
        { upTo: 3, color: '#f4a623' },
    ],
    fallbackColor: '#d6342f',
    remainderColor: '#e0e0e0',
    pickRatio: function pickNodesInAutomation(raw: unknown) {
        const m = readDashboardMetrics(raw)
        if (m === null) return null
        return { num: m.automation_count, denom: m.operational_count }
    },
})

// Average MTTR gauge — weighted mean across all buckets in the selected
// window, arc ceiling = P95 of individual repair durations (server-computed).
// When P95 is unavailable the gauge shows no-data.
type MTTRSeriesPoint = {
    mean_seconds?: number | null
    repair_count: number
}

function formatMTTRDuration(hours: number): string {
    if (hours < 1 / 60) return `${Math.round(hours * 3600)}s`
    if (hours < 1) return `${Math.round(hours * 60)}m`
    if (hours < 24) return `${hours.toFixed(1)}h`
    return `${(hours / 24).toFixed(1)}d`
}

// Read P95 once at mount time — it's static data embedded in the page HTML.
const mttrP95El = document.getElementById('mttr-p95-data')
const mttrP95Seconds: number | null = mttrP95El?.textContent?.trim()
    ? (JSON.parse(mttrP95El.textContent) as number | null)
    : null

mountPctGauge({
    mountId: 'mttr-average-gauge-root',
    dataId: 'mttr-line-chart-data',
    height: 250,
    title: 'Avg MTTR',
    infoTooltip:
        'Average time-to-repair across all automated repairs in the selected window. Arc ceiling is the P95 repair duration.',
    filledLabel: 'Avg MTTR',
    remainderLabel: 'Remaining to P95',
    noDataMessage: 'No repair completions in the current window.',
    thresholds: [],
    fallbackColor: '#3aa64a',
    remainderColor: '#e0e0e0',
    pickRatio: function pickMTTRAvg(raw: unknown) {
        const series = raw as Partial<{ points: MTTRSeriesPoint[] }>
        if (!Array.isArray(series?.points)) return null

        if (typeof mttrP95Seconds !== 'number' || mttrP95Seconds <= 0) {
            return { num: 0, denom: 0 }
        }

        let totalRepairs = 0
        let totalSeconds = 0
        for (const p of series.points) {
            if (
                typeof p?.repair_count === 'number' &&
                p.repair_count > 0 &&
                typeof p.mean_seconds === 'number'
            ) {
                totalRepairs += p.repair_count
                totalSeconds += p.mean_seconds * p.repair_count
            }
        }
        if (totalRepairs === 0) return { num: 0, denom: 0 }

        const avgHours = totalSeconds / totalRepairs / 3600
        const p95Hours = mttrP95Seconds / 3600
        return {
            num: Math.min(avgHours, p95Hours),
            denom: p95Hours,
            filledSegmentTooltip: `Avg MTTR: ${formatMTTRDuration(avgHours)}`,
            remainderSegmentTooltip: `P95: ${formatMTTRDuration(p95Hours)}`,
        }
    },
    formatValue: function formatMTTRValue(num: number) {
        return formatMTTRDuration(num)
    },
})

// Overdue Provider Nodes — share of nodes currently with provider whose
// latest unresolved ASSIGNED_TO_PROVIDER has been sitting past the assignment
// threshold (default 14 days). Lower is healthier; the threshold cutoffs are
// hardcoded for now and expected to move to per-cluster config once the
// vertical team gives feedback on the page.
type OverdueProviderResponse = {
    overdue_count: number
    total_count: number
    threshold_days: number
    node_list_text: string
    within_threshold_node_list_text: string
}

mountPctGauge({
    mountId: 'overdue-provider-gauge-root',
    dataId: 'overdue-provider-gauge-data',
    title: 'Nodes With Provider',
    infoTooltip:
        'Nodes currently assigned to the provider, grouped by time with provider.',
    filledLabel: 'Long-term',
    remainderLabel: 'Recent',
    noDataMessage: 'No nodes are currently with provider.',
    thresholds: [
        { upTo: 0.01, color: '#3aa64a' },
        { upTo: 10, color: '#f4a623' },
    ],
    fallbackColor: '#d6342f',
    remainderColor: '#e0e0e0',
    pickRatio: function pickOverdueProvider(raw: unknown) {
        const d = raw as Partial<OverdueProviderResponse>
        if (
            typeof d?.overdue_count !== 'number' ||
            typeof d.total_count !== 'number' ||
            typeof d.threshold_days !== 'number'
        ) {
            return null
        }
        const hasOverdueList =
            d.overdue_count > 0 && typeof d.node_list_text === 'string'
        const hasWithinThresholdList =
            typeof d.within_threshold_node_list_text === 'string' &&
            d.within_threshold_node_list_text.length > 0
        return {
            num: d.overdue_count,
            denom: d.total_count,
            infoTooltip: `Nodes with provider for more than ${d.threshold_days} days vs. within ${d.threshold_days} days.`,
            filledLabel: `> ${d.threshold_days} days`,
            remainderLabel: `≤ ${d.threshold_days} days`,
            filledSegmentTooltip: hasOverdueList ? d.node_list_text : undefined,
            remainderSegmentTooltip: hasWithinThresholdList
                ? d.within_threshold_node_list_text
                : undefined,
        }
    },
    // Show the absolute fraction in the center ("3 / 12") instead of the
    // percentage. With small denominators ("1 / 1") the fraction reads
    // more honestly than "100.0%".
    formatValue: function overdueFraction(num, denom) {
        return `${num} / ${denom}`
    },
})
