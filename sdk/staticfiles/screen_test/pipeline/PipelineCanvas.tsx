// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useReducer } from 'react'
import { Bucket } from './Bucket'
import { HandoffDrain } from './HandoffDrain'
import {
    computeLayout,
    defaultLayoutConfig,
    type LayoutConfig,
    type MeasureText,
    type RoutingArrowKind,
    type TextStyle,
} from './layout'
import { PhaseTank } from './PhaseTank'
import { PipeBody, PipeLabel } from './PipeEdge'
import { RoutingArrow } from './RoutingArrow'
import { routingColor, routingStyle } from './style'
import { measureTextWidth } from './svg-utils'
import type { PipelineGraphView } from './types'

type PipelineCanvasProps = {
    graph: PipelineGraphView
    config?: LayoutConfig
    phaseHrefFromId?: (phaseId: string) => string
    nodeHrefFromHostname?: (hostname: string) => string
}

const ARROW_KINDS: RoutingArrowKind[] = ['awaited_failure', 'unhealthy_failure']

const MARKER = {
    viewBox: '0 0 10 10',
    refX: 8,
    refY: 5,
    path: 'M 0 0 L 10 5 L 0 10 z',
}

// the SVG text inherits the page's font family, so labels are measured in
// that family at the size and weight their component draws them with
function pageTextMeasure(): MeasureText {
    const family = getComputedStyle(document.body).fontFamily
    if (!family) {
        throw new Error('page font family unavailable')
    }
    return function measurePageText(text: string, style: TextStyle) {
        return measureTextWidth(
            text,
            `${style.fontWeight} ${style.fontSize}px ${family}`
        )
    }
}

function countFontLoads(loads: number): number {
    return loads + 1
}

export function PipelineCanvas({
    graph,
    config = defaultLayoutConfig,
    phaseHrefFromId,
    nodeHrefFromHostname,
}: PipelineCanvasProps) {
    // until the page font loads, labels measure in a fallback font, so the
    // layout runs again whenever a font finishes loading
    const [, relayout] = useReducer(countFontLoads, 0)
    useEffect(function relayoutOnFontLoad() {
        document.fonts.addEventListener('loadingdone', relayout)
        return function stopRelayout() {
            document.fonts.removeEventListener('loadingdone', relayout)
        }
    }, [])
    const layout = computeLayout(graph, pageTextMeasure(), config)

    const phaseById = new Map(
        graph.phases.map(function indexPhase(phase) {
            return [phase.id, phase]
        })
    )
    const handoffById = new Map(
        graph.handoffs.map(function indexHandoff(handoff) {
            return [handoff.id, handoff]
        })
    )
    const phaseMetricById = new Map(
        graph.phaseMetrics.map(function indexPhaseMetric(metric) {
            return [metric.phaseId, metric]
        })
    )
    const handoffMetricById = new Map(
        graph.handoffMetrics.map(function indexHandoffMetric(metric) {
            return [metric.handoffId, metric]
        })
    )

    return (
        <svg
            role="group"
            aria-label={`pipeline ${graph.pipeline}`}
            viewBox={`0 0 ${layout.canvasWidth} ${layout.canvasHeight}`}
            width="100%"
            preserveAspectRatio="xMidYMid meet"
            style={{ display: 'block', maxHeight: 'calc(100vh - 160px)' }}
        >
            <style>
                {`
                .touchless-phase-link:is(:hover, :focus-visible) rect {
                    stroke: var(--nve-sys-text-link-hover-color);
                    stroke-width: 2.5px;
                }
                /* Let +N clicks reach the phase link behind the waffle. */
                .touchless-phase-link ~ g .touchless-waffle-overflow {
                    pointer-events: none;
                    fill: var(--nve-sys-text-link-color);
                }
                .touchless-phase-link:is(:hover, :focus-visible) ~ g .touchless-waffle-overflow {
                    fill: var(--nve-sys-text-link-hover-color);
                }
                `}
            </style>
            <defs>
                {ARROW_KINDS.map(function renderMarker(kind) {
                    return (
                        <marker
                            key={kind}
                            id={`routing-arrow-${kind}`}
                            viewBox={MARKER.viewBox}
                            refX={MARKER.refX}
                            refY={MARKER.refY}
                            markerWidth={routingStyle.markerSize}
                            markerHeight={routingStyle.markerSize}
                            orient="auto-start-reverse"
                        >
                            <path d={MARKER.path} fill={routingColor[kind]} />
                        </marker>
                    )
                })}
            </defs>

            <g aria-label="buckets">
                {layout.buckets.map(function renderBucket(bucket) {
                    return (
                        <Bucket
                            key={`bucket-${bucket.roleId}`}
                            layout={bucket}
                        />
                    )
                })}
            </g>

            <g aria-label="pipes">
                {layout.edges.map(function renderPipe(edge) {
                    return <PipeBody key={edge.edgeId} layout={edge} />
                })}
            </g>

            <g aria-label="phases">
                {layout.phases.map(function renderPhase(phaseLayout) {
                    const phase = phaseById.get(phaseLayout.phaseId)
                    if (!phase) {
                        return null
                    }
                    return (
                        <PhaseTank
                            key={phase.id}
                            phase={phase}
                            phaseHref={phaseHrefFromId?.(phase.id)}
                            metric={phaseMetricById.get(phase.id)}
                            layout={phaseLayout}
                            nodeHrefFromHostname={nodeHrefFromHostname}
                        />
                    )
                })}
            </g>

            <g aria-label="handoffs">
                {layout.handoffs.map(function renderHandoff(handoffLayout) {
                    const handoff = handoffById.get(handoffLayout.handoffId)
                    if (!handoff) {
                        return null
                    }
                    return (
                        <HandoffDrain
                            key={handoff.id}
                            handoff={handoff}
                            metric={handoffMetricById.get(handoff.id)}
                            layout={handoffLayout}
                            nodeHrefFromHostname={nodeHrefFromHostname}
                        />
                    )
                })}
            </g>

            <g aria-label="routing">
                {layout.routingArrows.map(function renderArrow(arrow) {
                    return <RoutingArrow key={arrow.id} layout={arrow} />
                })}
            </g>

            <g aria-label="pipe-labels">
                {layout.edges.map(function renderPipeLabel(edge) {
                    return <PipeLabel key={edge.edgeId} layout={edge} />
                })}
            </g>
        </svg>
    )
}
