// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type {
    HandoffNode,
    PhaseEdge,
    PhaseNode,
    PipelineGraphView,
} from './types'

export type Point = {
    x: number
    y: number
}

export type PhaseLayout = {
    phaseId: string
    x: number
    y: number
    width: number
    height: number
    center: Point
    leftAnchor: Point
    rightAnchor: Point
    topAnchor: Point
    bottomAnchor: Point
}

export type HandoffLayout = {
    handoffId: string
    x: number
    y: number
    width: number
    height: number
    center: Point
    leftAnchor: Point
    rightAnchor: Point
    topAnchor: Point
}

export type EdgeLayout = {
    edgeId: string
    waypoints: Point[]
    fromPhaseId: string
    fromPhaseLabel: string
    relationship: PhaseEdge['relationship'] | 'TO_HEALTHY_HANDOFF'
    runningWeight: number
    runningCount: number
    labelAnchor: Point
}

export type BucketLayout = {
    reservationName: string
    x: number
    y: number
    width: number
    height: number
    leftAnchor: Point
    topAnchor: Point
}

export type RoutingArrowKind =
    'TO_BREAKFIX' | 'TO_UNHEALTHY' | 'BREAKFIX_TO_BUCKET'

export type RoutingArrowLayout = {
    id: string
    waypoints: Point[]
    kind: RoutingArrowKind
    hasArrowhead: boolean
}

export type GraphLayout = {
    canvasWidth: number
    canvasHeight: number
    buckets: BucketLayout[]
    phases: PhaseLayout[]
    edges: EdgeLayout[]
    handoffs: HandoffLayout[]
    routingArrows: RoutingArrowLayout[]
}

// LayoutConfig holds the small set of dimensions a caller might want to tune.
// All other layout values are derived from these — bucket boxes from tank position,
// the routing corridor from the gap between tanks and handoffs, canvas size from
// content. The SVG itself scales to its container via viewBox + width=100%,
// so changing these affects internal proportions, not on-screen size
export type LayoutConfig = {
    tankWidth: number
    tankHeight: number
    // pipe length encodes latency: minTankGap when avgRunningSeconds=0,
    // maxTankGap when avgRunningSeconds >= latencyCap
    minTankGap: number
    maxTankGap: number
    latencyCap: number
    handoffWidth: number
    handoffHeight: number
    handoffGap: number
    sideMargin: number
    rowGap: number
    topMargin: number
    bucketPaddingX: number
    bucketLabelHeight: number
    bucketPaddingBottom: number
    // running count at which pipe thickness saturates to maxStroke. Above this,
    // the inline count keeps climbing but the pipe renders at full width
    runningCap: number
}

export const defaultLayoutConfig: LayoutConfig = {
    tankWidth: 160,
    tankHeight: 130,
    minTankGap: 80,
    maxTankGap: 280,
    latencyCap: 3600,
    handoffWidth: 220,
    handoffHeight: 80,
    handoffGap: 80,
    sideMargin: 80,
    rowGap: 160,
    topMargin: 80,
    bucketPaddingX: 24,
    bucketLabelHeight: 56,
    bucketPaddingBottom: 24,
    runningCap: 100,
}

export function computeLayout(
    graph: PipelineGraphView,
    config: LayoutConfig = defaultLayoutConfig
): GraphLayout {
    const d = derive(graph, config)
    const orderedPhases = [...graph.phases].sort(
        function comparePhaseOrder(a, b) {
            return a.order - b.order
        }
    )

    const phases = layoutPhases(orderedPhases, d, config)
    const phaseLookup = new Map(
        phases.map(function indexPhase(p) {
            return [p.phaseId, p]
        })
    )
    const buckets = layoutBuckets(orderedPhases, phases, config)
    const handoffs = layoutHandoffs(graph.handoffs, d, config)

    const phaseMetricByPhaseId = new Map(
        graph.phaseMetrics.map(function indexMetric(m) {
            return [m.phaseId, m]
        })
    )
    const phaseLabelById = new Map(
        graph.phases.map(function indexPhaseLabel(phase) {
            return [phase.id, phase.label]
        })
    )
    const edges: EdgeLayout[] = graph.edges.flatMap(
        function placeEdge(edge): EdgeLayout[] {
            const from = phaseLookup.get(edge.fromPhaseId)
            const to = phaseLookup.get(edge.toPhaseId)
            if (!from || !to) {
                return []
            }
            const running =
                phaseMetricByPhaseId.get(edge.fromPhaseId)?.runningNodeIds
                    .length ?? 0
            const waypoints: Point[] = [from.rightAnchor, to.leftAnchor]
            const labelAnchor: Point = {
                x: (from.rightAnchor.x + to.leftAnchor.x) / 2,
                y: from.rightAnchor.y,
            }
            return [
                {
                    edgeId: edge.id,
                    waypoints,
                    fromPhaseId: edge.fromPhaseId,
                    fromPhaseLabel:
                        phaseLabelById.get(edge.fromPhaseId) ??
                        edge.fromPhaseId,
                    relationship: edge.relationship,
                    runningWeight: Math.min(running / config.runningCap, 1),
                    runningCount: running,
                    labelAnchor,
                },
            ]
        }
    )

    const healthyHandoffNode = graph.handoffs.find(function isHealthy(node) {
        return node.kind === 'HEALTHY'
    })
    const healthyLayout = healthyHandoffNode
        ? layoutHealthyHandoff(healthyHandoffNode, d, config)
        : undefined
    const lastPhase = phases[phases.length - 1]
    if (healthyLayout && lastPhase) {
        const running =
            phaseMetricByPhaseId.get(lastPhase.phaseId)?.runningNodeIds
                .length ?? 0
        edges.push({
            edgeId: `${lastPhase.phaseId}-healthy`,
            waypoints: [lastPhase.rightAnchor, healthyLayout.leftAnchor],
            fromPhaseId: lastPhase.phaseId,
            fromPhaseLabel:
                phaseLabelById.get(lastPhase.phaseId) ?? lastPhase.phaseId,
            relationship: 'TO_HEALTHY_HANDOFF',
            runningWeight: Math.min(running / config.runningCap, 1),
            runningCount: running,
            labelAnchor: {
                x: (lastPhase.rightAnchor.x + healthyLayout.leftAnchor.x) / 2,
                y: lastPhase.rightAnchor.y,
            },
        })
    }

    // build handoffByKind for routing arrows (excludes Healthy — it's in the tank row)
    const handoffByKind = new Map<string, HandoffLayout>()
    graph.handoffs
        .filter(function notHealthy(h) {
            return h.kind !== 'HEALTHY'
        })
        .forEach(function indexByKind(node, index) {
            handoffByKind.set(node.kind, handoffs[index])
        })

    const edgeLookup = new Map(
        edges.map(function indexEdge(e) {
            return [e.edgeId, e]
        })
    )

    const routingArrows = layoutRoutingArrows(
        graph.handoffs,
        handoffByKind,
        phaseLookup,
        edgeLookup,
        buckets,
        d
    )

    return {
        canvasWidth: d.canvasWidth,
        canvasHeight: d.canvasHeight,
        buckets,
        phases,
        edges,
        handoffs: healthyLayout ? [...handoffs, healthyLayout] : handoffs,
        routingArrows,
    }
}

// derived values used by the layout functions. Keep this in one place so each
// callsite reads pre-computed corridor/canvas coords rather than recomputing.
// returnLaneY sits ABOVE the tanks (in the topMargin strip) so re-entry arrows
// can cross the canvas horizontally without overlapping the pipe row
type derived = {
    phaseRowWidth: number
    handoffRowWidth: number
    canvasWidth: number
    canvasHeight: number
    phaseStartX: number
    handoffStartX: number
    tankY: number
    handoffY: number
    corridorY: number
    returnLaneY: number
    sideLaneLeftX: number
    routeLaneStep: number
    bucketApproachOffset: number
    hasHandoffs: boolean
    // per-phase gap: key = phaseId of the source phase for each inter-phase edge
    gapByFromPhaseId: Map<string, number>
    // gap between WLST and Healthy (encodes WLST avgRunningSeconds)
    wlstHealthyGap: number
    healthyX: number
    healthyY: number
}

function phaseGap(avgRunningSeconds: number, c: LayoutConfig): number {
    const weight = Math.min(avgRunningSeconds / c.latencyCap, 1)
    return c.minTankGap + weight * (c.maxTankGap - c.minTankGap)
}

function derive(graph: PipelineGraphView, c: LayoutConfig): derived {
    const orderedPhases = [...graph.phases].sort(function compareOrder(a, b) {
        return a.order - b.order
    })
    const phaseCount = graph.phases.length
    const nonHealthyHandoffs = graph.handoffs.filter(function notHealthy(h) {
        return h.kind !== 'HEALTHY'
    })
    const handoffCount = nonHealthyHandoffs.length
    const hasHealthy = graph.handoffs.some(function isHealthy(h) {
        return h.kind === 'HEALTHY'
    })

    const metricByPhaseId = new Map(
        graph.phaseMetrics.map(function indexMetric(m) {
            return [m.phaseId, m]
        })
    )

    // per inter-phase edge gap keyed by fromPhaseId
    const gapByFromPhaseId = new Map<string, number>()
    for (const edge of graph.edges) {
        const avg =
            metricByPhaseId.get(edge.fromPhaseId)?.avgRunningSeconds ?? 0
        gapByFromPhaseId.set(edge.fromPhaseId, phaseGap(avg, c))
    }

    // WLST→Healthy gap based on last phase's avgRunningSeconds
    const lastPhase = orderedPhases[orderedPhases.length - 1]
    const lastAvg = lastPhase
        ? (metricByPhaseId.get(lastPhase.id)?.avgRunningSeconds ?? 0)
        : 0
    const wlstHealthyGap = phaseGap(lastAvg, c)

    let interPhaseGapSum = 0
    for (const gap of gapByFromPhaseId.values()) {
        interPhaseGapSum += gap
    }

    const phaseRowWidth =
        phaseCount * c.tankWidth +
        interPhaseGapSum +
        (hasHealthy ? wlstHealthyGap + c.handoffWidth : 0)

    const handoffRowWidth =
        handoffCount * c.handoffWidth +
        Math.max(0, handoffCount - 1) * c.handoffGap

    const innerWidth = Math.max(phaseRowWidth, handoffRowWidth)
    const canvasWidth = innerWidth + c.sideMargin * 2
    const phaseStartX = (canvasWidth - phaseRowWidth) / 2

    const tankY = c.topMargin + c.bucketLabelHeight
    const handoffY = tankY + c.tankHeight + c.rowGap
    const corridorY = tankY + c.tankHeight + c.rowGap / 2
    const canvasHeight =
        handoffCount > 0
            ? handoffY + c.handoffHeight + c.bucketPaddingBottom
            : tankY + c.tankHeight + c.bucketPaddingBottom

    // healthyX: right edge of last phase tank + wlstHealthyGap
    const wlstRightX = phaseStartX + phaseCount * c.tankWidth + interPhaseGapSum
    const healthyX = wlstRightX + wlstHealthyGap

    // center Healthy vertically in the tank row so WLST→Healthy is horizontal
    const healthyY = tankY + (c.tankHeight - c.handoffHeight) / 2

    return {
        phaseRowWidth,
        handoffRowWidth,
        canvasWidth,
        canvasHeight,
        phaseStartX,
        handoffStartX: (canvasWidth - handoffRowWidth) / 2,
        tankY,
        handoffY,
        corridorY,
        returnLaneY: c.topMargin / 2,
        sideLaneLeftX: c.sideMargin / 2,
        routeLaneStep: Math.max(8, c.rowGap * 0.08),
        bucketApproachOffset: c.bucketPaddingX - 4,
        hasHandoffs: handoffCount > 0,
        gapByFromPhaseId,
        wlstHealthyGap,
        healthyX,
        healthyY,
    }
}

function layoutPhases(
    orderedPhases: PhaseNode[],
    d: derived,
    c: LayoutConfig
): PhaseLayout[] {
    // Mutable cursor intentional: each phase is placed at the current x, then x
    // advances by tankWidth + the latency-encoded gap before the next phase
    //
    // reduce() would eliminate the let but requires an accumulator object and
    // O(n²) spread on every iteration — the local mutation is preferable here
    let x = d.phaseStartX
    return orderedPhases.map(function placePhase(phase) {
        const thisX = x
        const center: Point = {
            x: thisX + c.tankWidth / 2,
            y: d.tankY + c.tankHeight / 2,
        }
        const layout: PhaseLayout = {
            phaseId: phase.id,
            x: thisX,
            y: d.tankY,
            width: c.tankWidth,
            height: c.tankHeight,
            center,
            leftAnchor: { x: thisX, y: center.y },
            rightAnchor: { x: thisX + c.tankWidth, y: center.y },
            topAnchor: { x: center.x, y: d.tankY },
            bottomAnchor: { x: center.x, y: d.tankY + c.tankHeight },
        }
        const gap = d.gapByFromPhaseId.get(phase.id)
        if (gap !== undefined) {
            x += c.tankWidth + gap
        }
        return layout
    })
}

// Healthy moves to the tank row — only Breakfix and Unhealthy go in the bottom row
function layoutHandoffs(
    handoffNodes: HandoffNode[],
    d: derived,
    c: LayoutConfig
): HandoffLayout[] {
    const nonHealthy = handoffNodes.filter(function notHealthy(h) {
        return h.kind !== 'HEALTHY'
    })
    return nonHealthy.map(function placeHandoff(handoff, index) {
        const x = d.handoffStartX + index * (c.handoffWidth + c.handoffGap)
        const center: Point = {
            x: x + c.handoffWidth / 2,
            y: d.handoffY + c.handoffHeight / 2,
        }
        return {
            handoffId: handoff.id,
            x,
            y: d.handoffY,
            width: c.handoffWidth,
            height: c.handoffHeight,
            center,
            leftAnchor: { x, y: center.y },
            rightAnchor: { x: x + c.handoffWidth, y: center.y },
            topAnchor: { x: center.x, y: d.handoffY },
        }
    })
}

function layoutHealthyHandoff(
    healthyNode: HandoffNode,
    d: derived,
    c: LayoutConfig
): HandoffLayout {
    const x = d.healthyX
    const center: Point = {
        x: x + c.handoffWidth / 2,
        y: d.healthyY + c.handoffHeight / 2,
    }
    return {
        handoffId: healthyNode.id,
        x,
        y: d.healthyY,
        width: c.handoffWidth,
        height: c.handoffHeight,
        center,
        leftAnchor: { x, y: center.y },
        rightAnchor: { x: x + c.handoffWidth, y: center.y },
        topAnchor: { x: center.x, y: d.healthyY },
    }
}

function layoutBuckets(
    orderedPhases: PhaseNode[],
    phaseLayouts: PhaseLayout[],
    c: LayoutConfig
): BucketLayout[] {
    const groups = new Map<string, PhaseLayout[]>()
    orderedPhases.forEach(function groupByReservation(phase, index) {
        const key = phase.reservationName ?? ''
        if (!key) {
            return
        }
        const list = groups.get(key) ?? []
        list.push(phaseLayouts[index])
        groups.set(key, list)
    })

    const buckets: BucketLayout[] = []
    for (const [reservationName, members] of groups.entries()) {
        const minX = Math.min(
            ...members.map(function leftEdge(m) {
                return m.x
            })
        )
        const maxX = Math.max(
            ...members.map(function rightEdge(m) {
                return m.x + m.width
            })
        )
        const minY = Math.min(
            ...members.map(function topEdge(m) {
                return m.y
            })
        )
        const maxY = Math.max(
            ...members.map(function bottomEdge(m) {
                return m.y + m.height
            })
        )
        const x = minX - c.bucketPaddingX
        const y = minY - c.bucketLabelHeight
        const width = maxX - minX + c.bucketPaddingX * 2
        const height = maxY - minY + c.bucketLabelHeight + c.bucketPaddingBottom
        buckets.push({
            reservationName,
            x,
            y,
            width,
            height,
            leftAnchor: { x, y: y + height / 2 },
            topAnchor: { x: x + width / 2, y },
        })
    }
    buckets.sort(function byX(a, b) {
        return a.x - b.x
    })
    return buckets
}

function layoutRoutingArrows(
    handoffNodes: HandoffNode[],
    handoffByKind: Map<string, HandoffLayout>,
    phaseLookup: Map<string, PhaseLayout>,
    edgeLookup: Map<string, EdgeLayout>,
    buckets: BucketLayout[],
    d: derived
): RoutingArrowLayout[] {
    const arrows: RoutingArrowLayout[] = []

    handoffNodes.forEach(function routeHandoff(breakfixNode) {
        if (breakfixNode.kind !== 'BREAKFIX') {
            return
        }
        const breakfix = handoffByKind.get('BREAKFIX')
        const unhealthy = handoffByKind.get('UNHEALTHY')
        if (!breakfix) {
            return
        }

        const sourceId = breakfixNode.sourceId
        const src = sourceId
            ? (edgeLookup.get(sourceId)?.labelAnchor ??
              phaseLookup.get(sourceId)?.bottomAnchor ??
              null)
            : null

        if (src) {
            arrows.push({
                id: 'route-to-breakfix',
                waypoints: [
                    src,
                    { x: src.x, y: d.corridorY },
                    { x: breakfix.topAnchor.x, y: d.corridorY },
                    breakfix.topAnchor,
                ],
                kind: 'TO_BREAKFIX',
                hasArrowhead: true,
            })
        }

        if (unhealthy) {
            arrows.push({
                id: 'route-breakfix-unhealthy',
                waypoints: [breakfix.rightAnchor, unhealthy.leftAnchor],
                kind: 'TO_UNHEALTHY',
                hasArrowhead: true,
            })
        }

        const returnBucket = breakfixNode.targetId
            ? buckets.find(function matchTarget(b) {
                  return b.reservationName === breakfixNode.targetId
              })
            : undefined
        if (returnBucket) {
            const target = returnBucket.topAnchor
            arrows.push({
                id: 'route-breakfix-bucket',
                waypoints: [
                    breakfix.leftAnchor,
                    { x: d.sideLaneLeftX, y: breakfix.leftAnchor.y },
                    { x: d.sideLaneLeftX, y: d.returnLaneY },
                    { x: target.x, y: d.returnLaneY },
                    target,
                ],
                kind: 'BREAKFIX_TO_BUCKET',
                hasArrowhead: true,
            })
        }
    })

    return arrows
}
