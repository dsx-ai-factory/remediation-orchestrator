// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { StrictMode, useCallback, useEffect, useMemo, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { MultiSelect } from './components/MultiSelect'
import { DataTable, type Column } from './components/table/DataTable'
import { ForestPlotChart } from './components/charts/ForestPlotChart'
import { useAbortableFetch } from './components/useAbortableFetch'
import {
    aggregatesToForestPlotGroups,
    formatCell,
    groupAggregatesByTestMetric,
    metricRowKey,
    pairKey,
    pairLabel,
    parseConfigParams,
    serializeConfigParams,
} from './screen_test/compare-config'
import type {
    ConfigPair,
    MetricAggregate,
    MetricRow,
} from './screen_test/compare-config'

const SELECT_HINT = 'Select at least 2 (hw, sw) configs to compare'
const NO_DATA_HINT =
    'No metrics found for selected configs — ensure runs are tagged with hw_config: and sw_config: tags'

type CompareState =
    | { kind: 'idle' }
    | { kind: 'loading' }
    | { kind: 'data'; aggregates: MetricAggregate[]; pairs: ConfigPair[] }
    | { kind: 'error'; message: string }

async function fetchCompareAggregates(
    pairs: ConfigPair[],
    signal: AbortSignal
): Promise<MetricAggregate[]> {
    const resp = await window.maestro.fetch(
        `/api/v1/screen-test/metrics/compare?${serializeConfigParams(pairs)}`,
        { signal }
    )
    if (!resp.ok) {
        throw new Error((await resp.text()).trim() || `HTTP ${resp.status}`)
    }
    return resp.json()
}

function ComparePage() {
    const [availablePairs, setAvailablePairs] = useState<ConfigPair[]>([])
    const [selectedPairs, setSelectedPairs] = useState<ConfigPair[]>(
        function initSelected() {
            return parseConfigParams(window.location.search)
        }
    )
    const [state, setState] = useState<CompareState>({ kind: 'idle' })
    const { run } = useAbortableFetch()

    useEffect(function loadAvailablePairs() {
        const controller = new AbortController()
        window.maestro
            .fetch('/api/v1/screen-test/metrics/available-configs', {
                signal: controller.signal,
            })
            .then(function onResp(resp) {
                if (!resp.ok) {
                    throw new Error(`HTTP ${resp.status}`)
                }
                return resp.json()
            })
            .then(function onPairs(
                pairs: { hw_config: string; sw_config: string }[]
            ) {
                setAvailablePairs(
                    pairs.map((pair) => {
                        return {
                            hwConfig: pair.hw_config,
                            swConfig: pair.sw_config,
                        }
                    })
                )
            })
            .catch(function onErr(err: unknown) {
                if (err instanceof DOMException && err.name === 'AbortError') {
                    return
                }
                console.error('failed to load available configs', err)
            })
        return function cleanup() {
            controller.abort()
        }
    }, [])

    // Key on the ordered pair identities so the fetch re-runs on any selection
    // change without depending on the array's referential identity.
    const selectionKey = selectedPairs.map(pairKey).join('&')

    const loadCompare = useCallback(
        function loadCompare() {
            if (selectedPairs.length < 2) {
                setState({ kind: 'idle' })
                return
            }
            setState({ kind: 'loading' })
            run(
                function fetcher(signal) {
                    return fetchCompareAggregates(selectedPairs, signal)
                },
                {
                    onData: function onData(aggregates) {
                        // Capture the pairs that produced this data so the table
                        // and forest plot derive from one source. selectedPairs is
                        // fresh here: loadCompare is rekeyed on selectionKey.
                        setState({
                            kind: 'data',
                            aggregates,
                            pairs: selectedPairs,
                        })
                    },
                    onError: function onError(message) {
                        setState({ kind: 'error', message })
                    },
                }
            )
        },
        // selectedPairs is captured via selectionKey (see above); depending on
        // the array identity would re-run on unrelated re-renders.
        // eslint-disable-next-line react-hooks/exhaustive-deps
        [selectionKey, run]
    )

    useEffect(
        function runCompareOnSelection() {
            loadCompare()
        },
        [loadCompare]
    )

    const handleSelectionChange = useCallback(function handleSelectionChange(
        next: ConfigPair[]
    ) {
        setSelectedPairs(next)
        const serialized = serializeConfigParams(next)
        const url = serialized ? `?${serialized}` : window.location.pathname
        window.history.replaceState(null, '', url)
    }, [])

    // Inline pivot: one row per (test, metric), one column per selected pair.
    // Grouping/formatting live in compare-config (jest-tested); dynamic columns
    // are native to DataTable, so no separate CompareTable wrapper is needed.
    const rows = useMemo(
        function buildRows(): MetricRow[] {
            return state.kind === 'data'
                ? groupAggregatesByTestMetric(state.aggregates)
                : []
        },
        [state]
    )

    // Columns derive from the pairs captured in state, not the live
    // selectedPairs, so a selection change can't render new columns against the
    // previous fetch's rows. Both update together when the next fetch resolves.
    const columns = useMemo(
        function buildColumns(): Column<MetricRow>[] {
            const labelColumn: Column<MetricRow> = {
                id: 'test-metric',
                header: 'Test / Metric',
                render: function renderTestMetric(row) {
                    return `${row.testName} / ${row.metricName}`
                },
            }
            const pairs = state.kind === 'data' ? state.pairs : []
            const pairColumns = pairs.map((pair) => {
                const key = pairKey(pair)
                return {
                    id: key,
                    header: pairLabel(pair),
                    align: 'end',
                    render: function renderPairCell(row: MetricRow) {
                        return formatCell(row.byPair.get(key))
                    },
                } satisfies Column<MetricRow>
            })
            return [labelColumn, ...pairColumns]
        },
        [state]
    )

    const [page, setPage] = useState(1)
    const [pageSize, setPageSize] = useState(25)

    // DataTable's contract is that the parent resets the page when the row set
    // changes; otherwise narrowing the selection can strand a stale later page.
    useEffect(
        function resetPageOnRowsChange() {
            setPage(1)
        },
        [rows.length]
    )

    // One forest plot per metric so each gets its own x-axis: a shared axis
    // across metrics of different scales (e.g. GB/s vs us) would flatten the
    // smaller one. Same single-source rule as columns: pair the aggregates with
    // the pairs captured alongside them, never the live selection (Greptile P2).
    const forestGroups = useMemo(
        function buildForestGroups() {
            return state.kind === 'data'
                ? aggregatesToForestPlotGroups(state.aggregates, state.pairs)
                : []
        },
        [state]
    )

    const hasData = state.kind === 'data' && state.aggregates.length > 0

    return (
        <main nve-layout="column gap:lg pad:lg align:horizontal-stretch">
            <h1 nve-text="heading">Config Comparison</h1>
            <div nve-layout="row gap:md">
                <MultiSelect
                    label="Configs"
                    options={availablePairs}
                    selected={selectedPairs}
                    onChange={handleSelectionChange}
                    getLabel={pairLabel}
                    getKey={pairKey}
                    placeholder="Add a hw / sw config"
                    testId="config-multiselect"
                />
            </div>

            {state.kind === 'idle' ? (
                <nve-alert status="accent" data-testid="compare-empty">
                    {SELECT_HINT}
                </nve-alert>
            ) : null}

            {state.kind === 'loading' ? (
                <div
                    nve-layout="row gap:xs align:vertical-center"
                    data-testid="compare-loading"
                >
                    <nve-progress-ring size="sm" />
                    <span nve-text="label sm muted">Loading...</span>
                </div>
            ) : null}

            {state.kind === 'error' ? (
                <div nve-layout="column gap:sm" data-testid="compare-error">
                    <nve-alert status="danger">
                        {state.message || 'Failed to load comparison'}
                    </nve-alert>
                    <nve-button container="flat" onClick={loadCompare}>
                        <nve-icon name="refresh" />
                        Retry
                    </nve-button>
                </div>
            ) : null}

            {state.kind === 'data' && !hasData ? (
                <nve-alert status="accent" data-testid="compare-no-data">
                    {NO_DATA_HINT}
                </nve-alert>
            ) : null}

            {hasData && state.kind === 'data' ? (
                <div nve-layout="column gap:lg align:horizontal-stretch">
                    <DataTable
                        columns={columns}
                        rows={rows}
                        rowKey={function rowKeyOf(row) {
                            return metricRowKey(row.testName, row.metricName)
                        }}
                        testId="compare-table"
                        page={page}
                        pageSize={pageSize}
                        onPageChange={setPage}
                        onPageSizeChange={setPageSize}
                    />
                    {forestGroups.map(function renderForest(group) {
                        return (
                            <ForestPlotChart
                                key={group.metricName}
                                title={group.metricName}
                                state={{ status: 'data' }}
                                rows={group.rows}
                                xAxisLabel={group.unit ?? 'value'}
                                testId={`forest-plot-${group.metricName}`}
                            />
                        )
                    })}
                </div>
            ) : null}
        </main>
    )
}

const rootEl = document.getElementById('screen-test-compare-root')
if (!rootEl) {
    throw new Error('screen-test-compare-root mount point not found')
}
createRoot(rootEl).render(
    <StrictMode>
        <ComparePage />
    </StrictMode>
)
