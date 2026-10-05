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
import { StrictMode, useEffect, useMemo, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'

import type { Column } from './components/table/DataTable'
import { DataTable } from './components/table/DataTable'
import { useAbortableFetch } from './components/useAbortableFetch'
import { useUrlSyncedState } from './components/useUrlSyncedState'

// Mirrors Go results.OutlierResult in modules/screentest/results/threshold_models.go.
// Update both if fields change.
type OutlierResult = {
    hostname: string | null
    test_name: string
    metric_name: string
    hardware_config: string | null
    software_config: string | null
    value: number
    threshold_min: number | null
    threshold_max: number | null
    unit: string | null
    run_id: string
    timestamp: string
}

const DEFAULT_LOOKBACK_DAYS = 90
const MAX_LOOKBACK_DAYS = 365
// Free-typed input driving a fetch must be debounced (500ms house default);
// intermediate keystrokes would otherwise each dispatch a fetch and flip the
// page to loading.
const LOOKBACK_COMMIT_DEBOUNCE_MS = 500
const DEFAULT_PAGE_SIZE = 50

type FetchState =
    | { kind: 'loading' }
    | { kind: 'error'; message: string }
    | { kind: 'data'; outliers: OutlierResult[]; truncated: boolean }

function readLookbackFromUrl(): number {
    const raw = new URLSearchParams(window.location.search).get('lookback_days')
    if (!raw) return DEFAULT_LOOKBACK_DAYS
    const n = parseInt(raw, 10)
    if (!Number.isFinite(n) || n < 1) return DEFAULT_LOOKBACK_DAYS
    return Math.min(n, MAX_LOOKBACK_DAYS)
}

function writeLookbackToUrl(lookback: number): void {
    const params = new URLSearchParams(window.location.search)
    params.set('lookback_days', String(lookback))
    window.history.replaceState({}, '', `${window.location.pathname}?${params}`)
}

// Derived from the columns so it can never drift from the groupable flags
// (buildOutlierColumns and its helpers are hoisted function declarations, so this
// is safe at module scope). Used to validate the group_by URL param before render.
const GROUPABLE_COLUMN_IDS: ReadonlySet<string> = new Set(
    buildOutlierColumns()
        .filter((col) => col.groupable && col.groupKey)
        .map((col) => col.id)
)

// Absent or unknown group_by defaults to hostname; an explicit empty value
// is the operator's None choice and must survive reloads.
function readGroupByFromUrl(): string {
    const raw = new URLSearchParams(window.location.search).get('group_by')
    if (raw === '') return ''
    return raw && GROUPABLE_COLUMN_IDS.has(raw) ? raw : 'hostname'
}

function writeGroupByToUrl(groupBy: string): void {
    const params = new URLSearchParams(window.location.search)
    params.set('group_by', groupBy)
    window.history.replaceState({}, '', `${window.location.pathname}?${params}`)
}

function OutlierDashboardApp() {
    const [lookback, setLookback] = useUrlSyncedState<number>(
        readLookbackFromUrl,
        writeLookbackToUrl
    )
    // The displayed text is decoupled from the committed lookback so the field
    // stays freely editable (including transient invalid states like "") while
    // commits — and the fetch they trigger — happen once per settled value.
    const [lookbackInput, setLookbackInput] = useState<string>(String(lookback))
    const [groupBy, setGroupBy] = useUrlSyncedState<string>(
        readGroupByFromUrl,
        writeGroupByToUrl
    )
    const commitTimerRef = useRef<number | undefined>(undefined)
    const [refetchCount, setRefetchCount] = useState<number>(0)
    const [page, setPage] = useState<number>(1)
    const [pageSize, setPageSize] = useState<number>(DEFAULT_PAGE_SIZE)
    const [state, setState] = useState<FetchState>({ kind: 'loading' })
    const { run } = useAbortableFetch()
    const prevLookbackRef = useRef<number>(lookback)
    // Columns are static now that the deep-link moved from a per-cell href to
    // the table's rowHref (which closes over lookback at the call site).
    const outlierColumns = useMemo(() => {
        return buildOutlierColumns()
    }, [])

    useEffect(
        function fetchOutliers(): void {
            setState({ kind: 'loading' })
            run(
                function fetchOutlierPage(
                    signal: AbortSignal
                ): Promise<{ outliers: OutlierResult[]; truncated: boolean }> {
                    return window.maestro
                        .fetch(
                            `/api/v1/screen-test/thresholds/outliers?lookback_days=${lookback}`,
                            { signal }
                        )
                        .then(function onResp(resp): Promise<{
                            outliers: OutlierResult[]
                            truncated: boolean
                        }> {
                            if (!resp.ok) {
                                throw new Error(`HTTP ${resp.status}`)
                            }
                            return resp.json() as Promise<{
                                outliers: OutlierResult[]
                                truncated: boolean
                            }>
                        })
                },
                {
                    onData: function onData(data: {
                        outliers: OutlierResult[]
                        truncated: boolean
                    }): void {
                        setState({
                            kind: 'data',
                            outliers: data.outliers ?? [],
                            truncated: data.truncated ?? false,
                        })
                        if (prevLookbackRef.current !== lookback) {
                            setPage(1)
                        }
                        prevLookbackRef.current = lookback
                    },
                    onError: function onError(message: string): void {
                        setState({ kind: 'error', message })
                    },
                }
            )
        },
        [lookback, refetchCount, run]
    )

    // Committed lookback changed — from our own commit or from popstate
    // (back/forward). Mirror it into the displayed text and drop any pending
    // commit: after our own commit no timer is pending, and on popstate a
    // stale timer must not override the navigation.
    useEffect(() => {
        window.clearTimeout(commitTimerRef.current)
        setLookbackInput(String(lookback))
    }, [lookback])

    useEffect(() => {
        return function clearPendingCommit(): void {
            window.clearTimeout(commitTimerRef.current)
        }
    }, [])

    // Clamps, then reconciles the displayed text with the committed value —
    // setLookback alone is a state no-op when the clamped value equals the
    // current lookback, which would leave stale text on screen.
    function commitLookback(n: number): void {
        const clamped = Math.min(n, MAX_LOOKBACK_DAYS)
        setLookbackInput(String(clamped))
        setLookback(clamped)
    }

    return (
        <section nve-layout="column gap:md" style={{ width: '100%' }}>
            <nve-input style={{ maxWidth: '240px' }}>
                <label>Lookback days</label>
                <input
                    type="number"
                    data-testid="lookback-days-input"
                    value={lookbackInput}
                    min={1}
                    max={MAX_LOOKBACK_DAYS}
                    onChange={(e: React.ChangeEvent<HTMLInputElement>) => {
                        const raw = e.target.value
                        setLookbackInput(raw)
                        window.clearTimeout(commitTimerRef.current)
                        const n = parseInt(raw, 10)
                        if (Number.isFinite(n) && n >= 1) {
                            commitTimerRef.current = window.setTimeout(() => {
                                commitLookback(n)
                            }, LOOKBACK_COMMIT_DEBOUNCE_MS)
                        }
                    }}
                    onBlur={() => {
                        window.clearTimeout(commitTimerRef.current)
                        const n = parseInt(lookbackInput, 10)
                        if (Number.isFinite(n) && n >= 1) {
                            commitLookback(n)
                        } else {
                            // Invalid text is transient only while editing;
                            // on blur snap back to the committed value.
                            setLookbackInput(String(lookback))
                        }
                    }}
                />
            </nve-input>

            {state.kind === 'loading' && (
                <p data-testid="outliers-loading">Loading outliers…</p>
            )}
            {state.kind === 'error' && (
                <nve-alert status="danger" data-testid="outliers-error">
                    <span>Failed to load outliers: {state.message}</span>
                    <nve-button
                        slot="actions"
                        onClick={function retry(): void {
                            setRefetchCount(function bump(c: number): number {
                                return c + 1
                            })
                        }}
                    >
                        Retry
                    </nve-button>
                </nve-alert>
            )}
            {state.kind === 'data' && state.outliers.length === 0 && (
                <p data-testid="outliers-empty">
                    No outliers in the selected window. Thresholds are
                    regenerated by a scheduled workflow; no outliers means
                    recent runs are within bounds.
                </p>
            )}
            {state.kind === 'data' && state.truncated && (
                <nve-alert status="accent" data-testid="outliers-truncated">
                    Results truncated — narrow the lookback window to see all
                    rows.
                </nve-alert>
            )}
            {state.kind === 'data' && state.outliers.length > 0 && (
                <DataTable
                    columns={outlierColumns}
                    rows={state.outliers}
                    rowKey={outlierRowKey}
                    testId="outlier"
                    page={page}
                    pageSize={pageSize}
                    onPageChange={setPage}
                    onPageSizeChange={setPageSize}
                    groupBy={groupBy}
                    onGroupByChange={(columnId) => {
                        setGroupBy(columnId)
                        setPage(1)
                    }}
                    groupOrder="count"
                    rowHref={(r) => {
                        return investigateHref(r, lookback)
                    }}
                    rowHrefLabel={(r) => {
                        const host = r.hostname
                            ? ` on ${formatHostname(r.hostname)}`
                            : ''
                        return `Open Metric Explorer for ${r.test_name} / ${r.metric_name}${host}`
                    }}
                />
            )}
        </section>
    )
}

function formatValue(v: number | null, unit: string | null): string {
    if (v === null || !Number.isFinite(v)) return '—'
    const formatted = Number.isInteger(v) ? String(v) : v.toFixed(2)
    return unit ? `${formatted} ${unit}` : formatted
}

function formatConfig(hw: string | null, sw: string | null): string {
    if (hw && sw) return `${hw} / ${sw}`
    if (hw) return hw
    if (sw) return sw
    return '(global)'
}

function formatHostname(h: string | null): string {
    return h ?? '(test-level)'
}

function formatTimestamp(iso: string): string {
    const d = new Date(iso)
    if (Number.isNaN(d.getTime())) return iso
    const stamp = d.toISOString().replace('T', ' ').slice(0, 19)
    return `${stamp} UTC`
}

function investigateHref(r: OutlierResult, lookback: number): string {
    const params = new URLSearchParams({
        test_name: r.test_name,
        metric_name: r.metric_name,
        time_range: `${lookback}d`,
    })
    // The link reflects what the operator is investigating: per-host outliers
    // scope the explorer to that host; test-level outliers stay unscoped.
    if (r.hostname !== null) {
        params.set('node_filter', r.hostname)
    }
    return `/screen-test/metrics/explore?${params.toString()}`
}

function buildOutlierColumns(): readonly Column<OutlierResult>[] {
    return [
        {
            id: 'hostname',
            header: 'Hostname',
            width: '11%',
            groupable: true,
            groupKey: (r: OutlierResult) => {
                return formatHostname(r.hostname)
            },
            render: (r: OutlierResult) => {
                return formatHostname(r.hostname)
            },
        },
        {
            id: 'test',
            header: 'Test',
            width: '12%',
            render: (r: OutlierResult) => {
                return r.test_name
            },
        },
        {
            id: 'metric',
            header: 'Metric',
            width: '11%',
            groupable: true,
            groupByLabel: 'Metric',
            groupKey: (r: OutlierResult) => {
                return `${r.test_name} / ${r.metric_name} / ${formatConfig(r.hardware_config, r.software_config)}`
            },
            render: (r: OutlierResult) => {
                return r.metric_name
            },
        },
        {
            id: 'config',
            header: 'Config',
            width: '10%',
            groupable: true,
            groupByLabel: 'Config',
            groupKey: (r: OutlierResult) => {
                return formatConfig(r.hardware_config, r.software_config)
            },
            render: (r: OutlierResult) => {
                return formatConfig(r.hardware_config, r.software_config)
            },
        },
        {
            id: 'value',
            header: 'Value',
            width: '9%',
            align: 'end',
            render: (r: OutlierResult) => {
                return formatValue(r.value, r.unit)
            },
        },
        {
            id: 'ucl',
            header: 'Upper Control Limit',
            width: '12%',
            align: 'end',
            render: (r: OutlierResult) => {
                return formatValue(r.threshold_max, r.unit)
            },
        },
        {
            id: 'lcl',
            header: 'Lower Control Limit',
            width: '12%',
            align: 'end',
            render: (r: OutlierResult) => {
                return formatValue(r.threshold_min, r.unit)
            },
        },
        {
            id: 'run_id',
            header: 'Run ID',
            width: '11%',
            groupable: true,
            groupByLabel: 'Run',
            groupKey: (r: OutlierResult) => {
                return r.run_id
            },
            render: (r: OutlierResult) => {
                return r.run_id
            },
        },
        {
            id: 'timestamp',
            header: 'Timestamp',
            width: '12%',
            render: (r: OutlierResult) => {
                return formatTimestamp(r.timestamp)
            },
        },
    ]
}

// Aggregate (per-test) metrics store hostname as NULL; fold it into the key
// as a fixed token so those rows still get distinct, stable identities.
function outlierRowKey(r: OutlierResult): string {
    const hostnameKey = r.hostname === null ? '__null__' : r.hostname
    return `${r.run_id}|${hostnameKey}|${r.test_name}|${r.metric_name}`
}

const rootEl = document.getElementById('screen-test-outliers-root')
if (!rootEl) throw new Error('screen-test-outliers-root element not found')
createRoot(rootEl).render(
    <StrictMode>
        <OutlierDashboardApp />
    </StrictMode>
)
