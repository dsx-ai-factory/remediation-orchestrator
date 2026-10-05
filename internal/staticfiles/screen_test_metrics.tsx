// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type * as React from 'react'
import {
    StrictMode,
    useCallback,
    useEffect,
    useMemo,
    useRef,
    useState,
} from 'react'
import { createRoot } from 'react-dom/client'

import { FilterBar } from './components/FilterBar'
import { SelectFilter } from './components/SelectFilter'
import { TagsInput } from './components/TagsInput'
import { TextFilter } from './components/TextFilter'
import { TimeRangePicker } from './components/TimeRangePicker'
import type { TimeRangeValue } from './components/TimeRangePicker'
import { useAbortableFetch } from './components/useAbortableFetch'
import { useUrlSyncedState } from './components/useUrlSyncedState'

import './components/charts/register-date-adapter'
import { BarChart } from './components/charts/BarChart'
import { BoxPlotChart } from './components/charts/BoxPlotChart'
import { LineChart } from './components/charts/LineChart'
import type { ReferenceBand } from './components/charts/chart-types'
import { ScatterChart } from './components/charts/ScatterChart'
import type { ChartCardState } from './components/charts/ChartCard'
import { chartTimeUnit, formatBound } from './components/charts/chart-utils'

import type { MetricTrendChartData } from './screen_test/metric-trend-types'
import {
    groupByHostname,
    toBoxInputs,
    toDistDatasets,
    toTrendDatasets,
} from './screen_test/metric-trend-adapters'

type TestMetricMap = Record<string, string[]>

type Filters = {
    testName: string
    metricName: string
    nodeFilter: string
    tags: string[]
    hwConfig: string
    swConfig: string
    timeRange: TimeRangeValue
}

type MetricStats = {
    count: number
    mean: number
    median: number
    std_dev: number
    p10: number
    p90: number
    min: number
    max: number
    outlier_count: number
}

type StatField = { key: keyof MetricStats; testId: string; noUnit?: boolean }

const STAT_FIELDS: StatField[] = [
    { key: 'count', testId: 'stat-count', noUnit: true },
    { key: 'min', testId: 'stat-min' },
    { key: 'p10', testId: 'stat-p10' },
    { key: 'mean', testId: 'stat-mean' },
    { key: 'std_dev', testId: 'stat-stddev' },
    { key: 'p90', testId: 'stat-p90' },
    { key: 'max', testId: 'stat-max' },
    { key: 'outlier_count', testId: 'stat-outliers', noUnit: true },
]

type MetricTrendResult = MetricTrendChartData & { stats: MetricStats }

type FetchResult =
    | { kind: 'idle' }
    | { kind: 'data'; data: MetricTrendResult; referenceBand?: ReferenceBand }
    | { kind: 'error'; message: string }

type PageState =
    | 'idle'
    | 'needs_metric'
    | 'loading'
    | 'data'
    | 'empty'
    | 'empty_filtered'
    | 'error'

const EMPTY_STATE_MESSAGES: Record<PageState, string> = {
    idle: 'Select a test and metric to explore trends.',
    needs_metric: 'Select a metric above to load data.',
    loading: 'Loading…',
    data: '',
    empty: 'No data in this time range — try a wider range.',
    empty_filtered:
        'No results matched your filters — try a wider time range or different filters.',
    error: '',
}

function derivePageState(
    filters: Filters,
    fetchResult: FetchResult,
    isPending: boolean
): PageState {
    if (!filters.testName) return 'idle'
    if (!filters.metricName) return 'needs_metric'
    // fetchResult stays kind:'idle' until the very first dispatch resolves;
    // treat that as loading so the spinner shows during the initial fetch.
    if (isPending || fetchResult.kind === 'idle') return 'loading'
    if (fetchResult.kind === 'error') return 'error'
    if (fetchResult.kind === 'data') {
        const hasFilters =
            filters.nodeFilter.trim() !== '' || filters.tags.length > 0
        if (fetchResult.data.stats.count === 0) {
            return hasFilters ? 'empty_filtered' : 'empty'
        }
        return 'data'
    }
    return 'idle'
}

const DEFAULT_TIME_RANGE: TimeRangeValue = { type: 'relative', range: '30d' }

const MS_PER_DAY = 86_400_000

function resolveTimeRange(tr: TimeRangeValue): { from: string; to: string } {
    if (tr.type === 'absolute') {
        return {
            from: new Date(tr.from).toISOString(),
            to: new Date(`${tr.to}T23:59:59Z`).toISOString(),
        }
    }
    const match = /^(\d+)d$/.exec(tr.range)
    const days = match ? parseInt(match[1], 10) : 30
    const toDate = new Date()
    const fromDate = new Date(toDate.getTime() - days * MS_PER_DAY)
    return { from: fromDate.toISOString(), to: toDate.toISOString() }
}

async function fetchMetricTrend(
    filters: Filters,
    signal: AbortSignal
): Promise<MetricTrendResult> {
    const params = new URLSearchParams({
        test_name: filters.testName,
        metric_name: filters.metricName,
    })
    const { from, to } = resolveTimeRange(filters.timeRange)
    params.set('from', from)
    params.set('to', to)
    if (filters.nodeFilter) params.set('node_filter', filters.nodeFilter)
    if (filters.tags.length) params.set('tags', filters.tags.join(','))
    // Dedicated config params (AND semantics), not merged into the OR'd tags.
    if (filters.hwConfig) params.set('hw_config', filters.hwConfig)
    if (filters.swConfig) params.set('sw_config', filters.swConfig)

    const resp = await window.maestro.fetch(
        `/api/v1/screen-test/metrics/data?${params.toString()}`,
        { signal }
    )
    if (!resp.ok) {
        throw new Error((await resp.text()).trim() || `HTTP ${resp.status}`)
    }
    const body: MetricTrendResult = await resp.json()
    return body
}

// Thresholds are computed by a separate scheduled process, not from the data
// on screen, so the band caption carries its generation date as a freshness
// signal. Returns undefined for a missing or unparseable timestamp so the row
// is simply omitted.
function formatThresholdFreshness(raw: string | null): string | undefined {
    if (!raw) {
        return undefined
    }
    const generatedAt = new Date(raw)
    if (Number.isNaN(generatedAt.getTime())) {
        return undefined
    }
    const date = generatedAt.toLocaleDateString(undefined, {
        year: 'numeric',
        month: 'short',
        day: 'numeric',
    })
    return `Threshold generated ${date}`
}

// The band is a decorative overlay, so every absence and failure degrades to
// undefined (no band, chart unchanged): a metric without an active threshold
// gets 200 with an empty object (absent fields), and any failure is warned
// to the console but never surfaced to the operator. Aborts rethrow so
// callers can distinguish cancellation.
async function fetchThresholdBand(
    filters: Filters,
    signal: AbortSignal
): Promise<ReferenceBand | undefined> {
    try {
        const params = new URLSearchParams({
            test_name: filters.testName,
            metric_name: filters.metricName,
        })
        // Per-config band when a config is selected; the endpoint falls back to
        // the global band when no per-config threshold exists.
        if (filters.hwConfig) params.set('hw_config', filters.hwConfig)
        if (filters.swConfig) params.set('sw_config', filters.swConfig)
        const resp = await window.maestro.fetch(
            `/api/v1/screen-test/thresholds?${params.toString()}`,
            { signal }
        )
        if (!resp.ok) throw new Error(`HTTP ${resp.status}`)
        const threshold: {
            threshold_min: number | null
            threshold_max: number | null
            unit: string | null
            sample_count: number | null
            generated_at: string | null
        } = await resp.json()
        const min = threshold.threshold_min
        const max = threshold.threshold_max
        if (
            min == null ||
            max == null ||
            !Number.isFinite(min) ||
            !Number.isFinite(max) ||
            min > max
        ) {
            return undefined
        }
        const unitSuffix = threshold.unit ? ` ${threshold.unit}` : ''
        const samples =
            threshold.sample_count == null
                ? ''
                : ` (${threshold.sample_count} samples)`
        return {
            min,
            max,
            label: `UCL: ${formatBound(max)}${unitSuffix} / LCL: ${formatBound(min)}${unitSuffix}${samples}`,
            subLabel: formatThresholdFreshness(threshold.generated_at),
        }
    } catch (err: unknown) {
        if ((err as Error)?.name === 'AbortError') {
            throw err
        }
        console.warn('threshold lookup failed; rendering without band:', err)
        return undefined
    }
}

function getTestMetricMap(): TestMetricMap {
    const el = document.getElementById('test-metric-map')
    if (!el?.textContent) return {}
    return JSON.parse(el.textContent) as TestMetricMap
}

function readUrlFilters(
    testMetricMap: TestMetricMap
): Partial<Filters> & { error?: string } {
    const params = new URLSearchParams(window.location.search)
    const testName = params.get('test_name') ?? ''
    const metricName = params.get('metric_name') ?? ''
    const nodeFilter = params.get('node_filter') ?? ''
    const hwConfig = params.get('hw_config') ?? ''
    const swConfig = params.get('sw_config') ?? ''
    const tagsRaw = params.get('tags') ?? ''
    const tags = tagsRaw
        ? tagsRaw
              .split(',')
              .map((t) => t.trim())
              .filter(Boolean)
        : []

    const timeRangeParam = params.get('time_range')
    const fromParam = params.get('from')
    const toParam = params.get('to')
    if (timeRangeParam && (fromParam || toParam)) {
        return {
            error: 'URL has both relative (time_range) and absolute (from/to) range — please pick one.',
        }
    }

    let timeRange: TimeRangeValue = DEFAULT_TIME_RANGE
    if (fromParam && toParam) {
        timeRange = { type: 'absolute', from: fromParam, to: toParam }
    } else if (timeRangeParam && /^\d+d$/.test(timeRangeParam)) {
        timeRange = { type: 'relative', range: timeRangeParam }
    }

    return {
        testName: testMetricMap[testName] ? testName : '',
        metricName: testMetricMap[testName]?.includes(metricName)
            ? metricName
            : '',
        nodeFilter,
        tags,
        hwConfig,
        swConfig,
        timeRange,
    }
}

function writeUrlFilters(filters: Filters): void {
    const url = new URL(window.location.href)
    const set = function set(key: string, value: string) {
        if (value) url.searchParams.set(key, value)
        else url.searchParams.delete(key)
    }
    set('test_name', filters.testName)
    set('metric_name', filters.metricName)
    set('node_filter', filters.nodeFilter)
    set('hw_config', filters.hwConfig)
    set('sw_config', filters.swConfig)
    set('tags', filters.tags.join(','))
    if (filters.timeRange.type === 'relative') {
        set('time_range', filters.timeRange.range)
        url.searchParams.delete('from')
        url.searchParams.delete('to')
    } else {
        set('from', filters.timeRange.from)
        set('to', filters.timeRange.to)
        url.searchParams.delete('time_range')
    }
    window.history.replaceState(null, '', url.toString())
}

function formatStat(value: number, isCount: boolean, unit: string): string {
    if (isCount) return String(value)
    const formatted = formatBound(value)
    return unit ? `${formatted} ${unit}` : formatted
}

type StatsTableProps = { stats: MetricStats; unit: string }

function StatsTable({ stats, unit }: StatsTableProps) {
    return (
        <nve-card data-testid="stats-card">
            <nve-card-header>
                <h2 nve-text="heading sm medium">Summary Statistics</h2>
            </nve-card-header>
            <nve-card-content>
                <table className="metric-stats-table">
                    <thead>
                        <tr>
                            <th>Count</th>
                            <th>Min</th>
                            <th>P10</th>
                            <th>Mean</th>
                            <th>Std Dev</th>
                            <th>P90</th>
                            <th>Max</th>
                            <th>Outliers</th>
                        </tr>
                    </thead>
                    <tbody>
                        <tr>
                            {STAT_FIELDS.map((field) => {
                                return (
                                    <td
                                        key={field.testId}
                                        data-testid={field.testId}
                                    >
                                        {formatStat(
                                            stats[field.key],
                                            field.noUnit ?? false,
                                            field.noUnit ? '' : unit
                                        )}
                                    </td>
                                )
                            })}
                        </tr>
                    </tbody>
                </table>
            </nve-card-content>
        </nve-card>
    )
}

function filtersFromPartial(p: Partial<Filters>): Filters {
    return {
        testName: p.testName ?? '',
        metricName: p.metricName ?? '',
        nodeFilter: p.nodeFilter ?? '',
        tags: p.tags ?? [],
        hwConfig: p.hwConfig ?? '',
        swConfig: p.swConfig ?? '',
        timeRange: p.timeRange ?? DEFAULT_TIME_RANGE,
    }
}

function useFiltersUrlSync(testMetricMap: TestMetricMap): {
    filters: Filters
    setFilters: React.Dispatch<React.SetStateAction<Filters>>
    initialUrlError: string | undefined
} {
    const initial = useMemo(
        () => readUrlFilters(testMetricMap),
        [testMetricMap]
    )
    const [filters, setFilters] = useUrlSyncedState<Filters>(
        function readFilters(): Filters {
            return filtersFromPartial(readUrlFilters(testMetricMap))
        },
        writeUrlFilters
    )

    return { filters, setFilters, initialUrlError: initial.error }
}

function useFilterDrivenFetch(filters: Filters): {
    fetchResult: FetchResult
    isPending: boolean
} {
    const [fetchResult, setFetchResult] = useState<FetchResult>({
        kind: 'idle',
    })
    const [isPending, setIsPending] = useState(false)
    const { run, abort } = useAbortableFetch()
    const prevFiltersRef = useRef<Filters | null>(null)

    const dispatchFetch = useCallback(
        (nextFilters: Filters) => {
            if (!nextFilters.testName || !nextFilters.metricName) {
                setFetchResult({ kind: 'idle' })
                setIsPending(false)
                return
            }
            if (nextFilters.timeRange.type === 'absolute') {
                const fromMs = Date.parse(nextFilters.timeRange.from)
                const toMs = Date.parse(nextFilters.timeRange.to)
                if (
                    Number.isFinite(fromMs) &&
                    Number.isFinite(toMs) &&
                    fromMs > toMs
                ) {
                    setFetchResult({
                        kind: 'error',
                        message:
                            'Custom range "from" is after "to" — pick a range where the start date comes first.',
                    })
                    setIsPending(false)
                    return
                }
            }
            setIsPending(true)
            run(
                (signal: AbortSignal) => {
                    // Joined on purpose: charts render once with band and
                    // data together (no two-phase flicker), at the cost of
                    // gating the trend on the threshold lookup — acceptable
                    // for a same-service indexed read that soft-fails.
                    return Promise.all([
                        fetchMetricTrend(nextFilters, signal),
                        fetchThresholdBand(nextFilters, signal),
                    ])
                },
                {
                    onData: ([data, referenceBand]: [
                        MetricTrendResult,
                        ReferenceBand | undefined,
                    ]) => {
                        setFetchResult({ kind: 'data', data, referenceBand })
                        setIsPending(false)
                    },
                    onError: (message: string) => {
                        setFetchResult({ kind: 'error', message })
                        setIsPending(false)
                    },
                }
            )
        },
        [run]
    )

    useEffect(() => {
        const prev = prevFiltersRef.current
        prevFiltersRef.current = filters
        const immediateChanged =
            prev != null &&
            (prev.testName !== filters.testName ||
                prev.metricName !== filters.metricName ||
                prev.timeRange !== filters.timeRange)
        const isFirstFire = prev == null
        const delay = isFirstFire || immediateChanged ? 0 : 500
        const handle = setTimeout(() => dispatchFetch(filters), delay)
        return () => {
            clearTimeout(handle)
            abort()
        }
    }, [filters, dispatchFetch, abort])

    return { fetchResult, isPending }
}

function MetricExplorerApp() {
    const testMetricMap = useMemo(getTestMetricMap, [])
    const { filters, setFilters, initialUrlError } =
        useFiltersUrlSync(testMetricMap)
    const { fetchResult, isPending } = useFilterDrivenFetch(filters)

    const pageState = derivePageState(filters, fetchResult, isPending)
    const testNames = useMemo(
        () => Object.keys(testMetricMap).sort(),
        [testMetricMap]
    )
    const metricNames = testMetricMap[filters.testName] ?? []

    const [configPairs, setConfigPairs] = useState<
        { hw_config: string; sw_config: string }[]
    >([])
    useEffect(() => {
        const controller = new AbortController()
        window.maestro
            .fetch('/api/v1/screen-test/metrics/available-configs', {
                signal: controller.signal,
            })
            .then((r) => {
                if (!r.ok) {
                    throw new Error(`HTTP ${r.status}`)
                }
                return r.json()
            })
            .then((pairs) => setConfigPairs(pairs))
            .catch((err) => {
                // Unmount aborts the in-flight request; that rejection is
                // expected and ignored. A real failure leaves the config
                // dropdowns empty (optional refinement) but is surfaced so an
                // endpoint error stays diagnosable rather than silently hidden.
                if (err instanceof DOMException && err.name === 'AbortError') {
                    return
                }
                console.error('failed to load available configs', err)
            })
        return () => controller.abort()
    }, [])
    const hwConfigOptions = useMemo(
        () => Array.from(new Set(configPairs.map((p) => p.hw_config))).sort(),
        [configPairs]
    )
    const swConfigOptions = useMemo(
        () => Array.from(new Set(configPairs.map((p) => p.sw_config))).sort(),
        [configPairs]
    )

    const attentionTarget =
        pageState === 'idle'
            ? 'test-name-select'
            : pageState === 'needs_metric'
              ? 'metric-name-select'
              : null

    const errorMsg =
        fetchResult.kind === 'error'
            ? fetchResult.message
            : EMPTY_STATE_MESSAGES[pageState]

    const chartCardState: ChartCardState =
        pageState === 'loading'
            ? { status: 'loading' }
            : pageState === 'error'
              ? { status: 'error', message: errorMsg }
              : pageState === 'empty' || pageState === 'empty_filtered'
                ? { status: 'no-data' }
                : { status: 'data' }

    const timeRangeResolved = resolveTimeRange(filters.timeRange)
    const timeRangeFromDate = new Date(timeRangeResolved.from)
    const timeRangeToDate = new Date(timeRangeResolved.to)
    const timeUnit = chartTimeUnit(timeRangeFromDate, timeRangeToDate, {
        hour: 2 * MS_PER_DAY,
        day: 90 * MS_PER_DAY,
        week: 365 * MS_PER_DAY,
    })

    const data = fetchResult.kind === 'data' ? fetchResult.data : null
    const scatterDatasets = useMemo(
        () => (data ? groupByHostname(data.scatter_points ?? []) : []),
        [data]
    )
    const trendDatasets = useMemo(
        () => (data ? toTrendDatasets(data.trend_buckets ?? []) : []),
        [data]
    )
    const distDatasets = useMemo(
        () => (data ? toDistDatasets(data.hist_buckets ?? [], data.unit) : []),
        [data]
    )
    const boxInputs = useMemo(
        () => (data ? toBoxInputs(data.box_buckets ?? []) : []),
        [data]
    )

    return (
        <main nve-layout="column gap:lg pad:lg align:horizontal-stretch">
            <nve-breadcrumb>
                <nve-button container="flat">
                    <a href="/screen-test">Screen Tests</a>
                </nve-button>
                <span>Metric Explorer</span>
            </nve-breadcrumb>

            <nve-card>
                <nve-card-content>
                    <FilterBar attentionTarget={attentionTarget}>
                        <TimeRangePicker
                            value={filters.timeRange}
                            onChange={(timeRange) =>
                                setFilters((f) => ({ ...f, timeRange }))
                            }
                        />
                        <SelectFilter
                            label="Test Name"
                            testId="test-name-select"
                            value={filters.testName}
                            options={testNames}
                            placeholder="Select a test..."
                            onValueChange={(testName) =>
                                setFilters((f) => ({
                                    ...f,
                                    testName,
                                    metricName: '',
                                }))
                            }
                        />
                        <SelectFilter
                            label="Metric Name"
                            testId="metric-name-select"
                            value={filters.metricName}
                            options={metricNames}
                            placeholder="Select a metric..."
                            onValueChange={(metricName) =>
                                setFilters((f) => ({ ...f, metricName }))
                            }
                        />
                        <SelectFilter
                            label="Hardware Config"
                            testId="hw-config-select"
                            value={filters.hwConfig}
                            options={hwConfigOptions}
                            placeholder="Any hardware..."
                            onValueChange={(hwConfig) =>
                                setFilters((f) => ({ ...f, hwConfig }))
                            }
                        />
                        <SelectFilter
                            label="Software Config"
                            testId="sw-config-select"
                            value={filters.swConfig}
                            options={swConfigOptions}
                            placeholder="Any software..."
                            onValueChange={(swConfig) =>
                                setFilters((f) => ({ ...f, swConfig }))
                            }
                        />
                        <TextFilter
                            label="Node Filter"
                            testId="node-filter-input"
                            value={filters.nodeFilter}
                            onValueChange={(nodeFilter) =>
                                setFilters((f) => ({ ...f, nodeFilter }))
                            }
                            placeholder="e.g. node[01-18] or regex"
                            helpText="Accepts Slurm node ranges (e.g. node[01-18]) or a regex pattern"
                        />
                        <TagsInput
                            tags={filters.tags}
                            setTags={(tags) =>
                                setFilters((f) => ({ ...f, tags }))
                            }
                            showCard={false}
                            showLabel
                        />
                    </FilterBar>
                </nve-card-content>
            </nve-card>

            {initialUrlError && (
                <nve-alert-group
                    status="warning"
                    prominence="emphasis"
                    container="full"
                    data-testid="url-conflict-banner"
                >
                    <nve-alert>{initialUrlError}</nve-alert>
                </nve-alert-group>
            )}

            {pageState !== 'data' && (
                <div
                    id="metrics-empty-state"
                    nve-layout="column gap:sm align:center"
                >
                    <nve-icon
                        name="chart-bar"
                        style={{
                            '--width': '40px',
                            '--height': '40px',
                        }}
                    />
                    <p id="metrics-empty-msg" nve-text="body md">
                        {pageState === 'error'
                            ? errorMsg || 'An error occurred.'
                            : EMPTY_STATE_MESSAGES[pageState]}
                    </p>
                </div>
            )}

            {pageState === 'data' && data && (
                <StatsTable stats={data.stats} unit={data.unit || ''} />
            )}

            {(pageState === 'loading' ||
                pageState === 'data' ||
                pageState === 'empty' ||
                pageState === 'empty_filtered' ||
                pageState === 'error') && (
                <div
                    id="charts-section"
                    style={{
                        display: 'flex',
                        flexDirection: 'column',
                        gap: 'var(--nve-ref-space-md)',
                    }}
                >
                    <div nve-layout="row gap:md">
                        <ScatterChart
                            title="Scatter — Per Node"
                            state={chartCardState}
                            testId="scatter-chart"
                            datasets={scatterDatasets}
                            timeRange={{
                                from: timeRangeFromDate,
                                to: timeRangeToDate,
                            }}
                            timeUnit={timeUnit}
                        />
                        <LineChart
                            title="Trend"
                            state={chartCardState}
                            testId="trend-chart"
                            datasets={trendDatasets}
                            timeUnit={timeUnit}
                            referenceBand={
                                fetchResult.kind === 'data'
                                    ? fetchResult.referenceBand
                                    : undefined
                            }
                        />
                    </div>
                    <div nve-layout="row gap:md">
                        <BarChart
                            title="Distribution"
                            state={chartCardState}
                            testId="dist-chart"
                            datasets={distDatasets}
                        />
                        <BoxPlotChart
                            title="By Run"
                            state={chartCardState}
                            testId="box-chart"
                            inputs={boxInputs}
                        />
                    </div>
                </div>
            )}
        </main>
    )
}

const rootEl = document.getElementById('screen-test-metrics-root')
if (!rootEl) throw new Error('screen-test-metrics-root element not found')
createRoot(rootEl).render(
    <StrictMode>
        <MetricExplorerApp />
    </StrictMode>
)
