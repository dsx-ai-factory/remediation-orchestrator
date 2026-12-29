// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { createRoot } from 'react-dom/client'
import { useState, useEffect } from 'react'

import { Page } from './screen_test/pipeline/Page'
import type {
    PipelineGraphView,
    PipelineOverviewStats,
} from './screen_test/pipeline/types'

const POLL_INTERVAL_MS = 30 * 60 * 1_000
const STATE_SUMMARY_URL = '/screen-test/pipeline/touchless/state-summary'
const OVERVIEW_URL = '/screen-test/pipeline/touchless/overview'

// carries the HTTP status so the page can name it without showing the body
class StateSummaryError extends Error {
    readonly status: number

    constructor(status: number) {
        super(`pipeline/state-summary: ${status}`)
        this.status = status
    }
}

async function fetchStateSummary(): Promise<PipelineGraphView> {
    const res = await window.maestro.fetch(STATE_SUMMARY_URL)
    if (!res.ok) {
        throw new StateSummaryError(res.status)
    }
    return res.json() as Promise<PipelineGraphView>
}

async function fetchOverview(): Promise<PipelineOverviewStats | null> {
    const res = await window.maestro.fetch(OVERVIEW_URL)
    if (!res.ok) {
        throw new Error(`pipeline/overview: ${res.status}`)
    }
    return res.json() as Promise<PipelineOverviewStats | null>
}

function PipelinePage({ hasDomainsSummary }: { hasDomainsSummary: boolean }) {
    const [graph, setGraph] = useState<PipelineGraphView | null>(null)
    const [overviewStats, setOverviewStats] =
        useState<PipelineOverviewStats | null>(null)
    // a failed refresh must not pass for a blank page or for current data;
    // status is null when the request never got an HTTP answer
    const [stateSummaryFailure, setStateSummaryFailure] = useState<{
        status: number | null
    } | null>(null)
    const [loadedAt, setLoadedAt] = useState<Date | null>(null)

    useEffect(function startPolling() {
        // each request updates the page as it settles, so a slow overview
        // cannot hold back the graph or a state-summary failure
        function poll() {
            fetchStateSummary().then(
                function showGraph(value) {
                    setGraph(value)
                    setLoadedAt(new Date())
                    setStateSummaryFailure(null)
                },
                function showStateSummaryFailure(reason: unknown) {
                    console.error(
                        'touchless pipeline state-summary failed',
                        reason
                    )
                    setStateSummaryFailure({
                        status:
                            reason instanceof StateSummaryError
                                ? reason.status
                                : null,
                    })
                }
            )
            fetchOverview().then(
                setOverviewStats,
                function logOverviewFailure(reason: unknown) {
                    console.error('touchless pipeline overview failed', reason)
                }
            )
        }

        poll()
        const id = setInterval(poll, POLL_INTERVAL_MS)
        return function cleanup() {
            clearInterval(id)
        }
    }, [])

    if (!graph) {
        if (!stateSummaryFailure) {
            return null
        }
        return (
            <nve-alert
                status="danger"
                data-testid="touchless-state-summary-error"
            >
                Could not load the pipeline state.
                {stateSummaryFailure.status !== null &&
                    ` (HTTP ${stateSummaryFailure.status})`}
            </nve-alert>
        )
    }
    return (
        <>
            {stateSummaryFailure && loadedAt && (
                <nve-alert
                    status="warning"
                    data-testid="touchless-state-summary-stale"
                >
                    The last refresh failed. Showing the pipeline state from{' '}
                    {loadedAt.toLocaleString()}.
                </nve-alert>
            )}
            <Page
                graph={graph}
                overviewStats={overviewStats}
                hasDomainsSummary={hasDomainsSummary}
            />
        </>
    )
}

document.addEventListener('DOMContentLoaded', function mountPipelinePage() {
    const rootElement = document.getElementById('screen-test-pipeline-root')
    if (!rootElement) {
        throw new Error('screen-test-pipeline-root element not found')
    }
    createRoot(rootElement).render(
        <PipelinePage
            hasDomainsSummary={rootElement.dataset.domainsSummary === 'true'}
        />
    )
})
