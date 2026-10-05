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
import { useState, useEffect } from 'react'

import { Page } from './screen_test/pipeline/Page'
import type {
    PipelineGraphView,
    PipelineOverviewStats,
} from './screen_test/pipeline/types'

const POLL_INTERVAL_MS = 30 * 60 * 1_000
const STATE_SUMMARY_URL = '/screen-test/pipeline/touchless/state-summary'
const OVERVIEW_URL = '/screen-test/pipeline/touchless/overview'

async function fetchStateSummary(): Promise<PipelineGraphView> {
    const res = await window.maestro.fetch(STATE_SUMMARY_URL)
    if (!res.ok) {
        throw new Error(`pipeline/state-summary: ${res.status}`)
    }
    return res.json() as Promise<PipelineGraphView>
}

async function fetchOverview(): Promise<PipelineOverviewStats> {
    const res = await window.maestro.fetch(OVERVIEW_URL)
    if (!res.ok) {
        throw new Error(`pipeline/overview: ${res.status}`)
    }
    return res.json() as Promise<PipelineOverviewStats>
}

function PipelinePage() {
    const [graph, setGraph] = useState<PipelineGraphView | null>(null)
    const [overviewStats, setOverviewStats] =
        useState<PipelineOverviewStats | null>(null)

    useEffect(function startPolling() {
        async function poll() {
            const [graphResult, overviewResult] = await Promise.allSettled([
                fetchStateSummary(),
                fetchOverview(),
            ])
            if (graphResult.status === 'fulfilled') {
                setGraph(graphResult.value)
            } else {
                console.error(
                    'touchless pipeline state-summary failed',
                    graphResult.reason
                )
            }
            if (overviewResult.status === 'fulfilled') {
                setOverviewStats(overviewResult.value)
            } else {
                console.error(
                    'touchless pipeline overview failed',
                    overviewResult.reason
                )
            }
        }

        poll()
        const id = setInterval(poll, POLL_INTERVAL_MS)
        return function cleanup() {
            clearInterval(id)
        }
    }, [])

    return graph ? <Page graph={graph} overviewStats={overviewStats} /> : null
}

document.addEventListener('DOMContentLoaded', function mountPipelinePage() {
    const rootElement = document.getElementById('screen-test-pipeline-root')
    if (!rootElement) {
        throw new Error('screen-test-pipeline-root element not found')
    }
    createRoot(rootElement).render(<PipelinePage />)
})
