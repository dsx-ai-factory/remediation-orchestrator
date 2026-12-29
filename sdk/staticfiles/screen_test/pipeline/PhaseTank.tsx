// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react'
import type { PhaseLayout } from './layout'
import { colors, tankStyle } from './style'
import type { PhaseMetrics, PhaseNode } from './types'
import { SvgWaffleChart } from './SvgWaffleChart'
import type { WaffleSegment, WaffleTooltipState } from './SvgWaffleChart'
import { ChartTooltip } from '../../components/charts/ChartTooltip'

type PhaseTankProps = {
    phase: PhaseNode
    phaseHref?: string
    metric?: PhaseMetrics
    layout: PhaseLayout
    nodeHrefFromHostname?: (hostname: string) => string
}

const STYLE = {
    cornerRadius: 12,
    strokeWidth: 1.5,
    labelOffsetY: 16,
    labelFontSize: 18,
    annotationFontSize: 10,
    annotationOffsetY: 14,
    annotationLineHeight: 13,
    emptyFontSize: 14,
}

type CellStatus = 'ready' | 'skipped' | 'errored' | 'failed'

// bottom-up fill order: READY is the water body, FAILED crests at the waterline
const RENDER_ORDER: CellStatus[] = ['ready', 'skipped', 'errored', 'failed']

const CELL_COLOR: Record<CellStatus, string> = {
    ready: tankStyle.cellReady,
    skipped: tankStyle.cellSkipped,
    errored: tankStyle.cellErrored,
    failed: tankStyle.cellFailed,
}

const STATUS_LABEL: Record<CellStatus, string> = {
    ready: 'Ready',
    skipped: 'Skipped',
    errored: 'Errored',
    failed: 'Failed',
}

// annotation order: worst status first
const ANNOTATION_ORDER: CellStatus[] = ['failed', 'errored', 'skipped', 'ready']

export function PhaseTank({
    phase,
    phaseHref,
    metric,
    layout,
    nodeHrefFromHostname,
}: PhaseTankProps) {
    const [tooltip, setTooltip] = useState<WaffleTooltipState | null>(null)

    const ready = metric?.readyNodeIds.length ?? 0
    const failed = metric?.failedNodeIds.length ?? 0
    const errored = metric?.erroredNodeIds.length ?? 0
    const skipped = metric?.skippedNodeIds.length ?? 0
    const total = ready + failed + errored + skipped

    const cx = layout.x + layout.width / 2
    const counts: Record<CellStatus, number> = {
        ready,
        skipped,
        errored,
        failed,
    }
    const hostnamesByStatus: Record<CellStatus, string[]> = {
        ready: metric?.readyNodeIds ?? [],
        skipped: metric?.skippedNodeIds ?? [],
        errored: metric?.erroredNodeIds ?? [],
        failed: metric?.failedNodeIds ?? [],
    }

    const segments: WaffleSegment[] = RENDER_ORDER.map(
        function toSegment(status) {
            return {
                count: counts[status],
                color: CELL_COLOR[status],
                label: STATUS_LABEL[status],
                hostnames: hostnamesByStatus[status],
            }
        }
    )

    const annotationSegments = ANNOTATION_ORDER.map(
        function toAnnotation(status) {
            return {
                label: STATUS_LABEL[status],
                count: counts[status],
                color: CELL_COLOR[status],
            }
        }
    ).filter(function nonZero(s) {
        return s.count > 0
    })

    const frame = (
        <>
            <rect
                x={layout.x}
                y={layout.y}
                width={layout.width}
                height={layout.height}
                rx={STYLE.cornerRadius}
                ry={STYLE.cornerRadius}
                fill={colors.surface2}
                stroke={colors.border}
                strokeWidth={STYLE.strokeWidth}
            />
            <text
                x={cx}
                y={layout.y - STYLE.labelOffsetY}
                textAnchor="middle"
                fontSize={STYLE.labelFontSize}
                fontWeight={600}
                fill={phaseHref ? undefined : colors.text}
            >
                {phase.label}
            </text>
        </>
    )

    return (
        <g aria-label={`phase ${phase.label}`}>
            {/* Keep node links above the frame, outside the phase link. */}
            {phaseHref ? (
                <a
                    className="touchless-phase-link"
                    href={phaseHref}
                    aria-label={`View domains sorted by ${phase.label}`}
                    nve-text="link no-visit"
                    fill="currentColor"
                >
                    {frame}
                </a>
            ) : (
                frame
            )}
            {total === 0 ? (
                <text
                    x={cx}
                    y={layout.y + layout.height / 2}
                    textAnchor="middle"
                    dominantBaseline="middle"
                    pointerEvents="none"
                    fontSize={STYLE.emptyFontSize}
                    fill={colors.textMuted}
                >
                    {'—'}
                </text>
            ) : (
                <SvgWaffleChart
                    x={layout.x}
                    y={layout.y}
                    width={layout.width}
                    height={layout.height}
                    segments={segments}
                    cellHrefFromHostname={nodeHrefFromHostname}
                    onCellHover={setTooltip}
                />
            )}
            <ChartTooltip
                hoverState={
                    tooltip
                        ? {
                              dataIndex: 0,
                              datasetIndex: 0,
                              clientX: tooltip.clientX,
                              clientY: tooltip.clientY,
                          }
                        : null
                }
                position="top"
                alignment="center"
                anchorOffset={{ x: 0, y: -8 }}
            >
                {tooltip && (
                    <span
                        style={{
                            display: 'inline-flex',
                            alignItems: 'center',
                            gap: '5px',
                        }}
                    >
                        <span
                            style={{
                                width: '8px',
                                height: '8px',
                                borderRadius: '2px',
                                background: tooltip.color,
                                flexShrink: 0,
                            }}
                        />
                        {tooltip.hostname}
                    </span>
                )}
            </ChartTooltip>

            {annotationSegments.map(function renderLine(seg, i) {
                return (
                    <text
                        key={seg.label}
                        x={cx}
                        y={
                            layout.y +
                            layout.height +
                            STYLE.annotationOffsetY +
                            i * STYLE.annotationLineHeight
                        }
                        textAnchor="middle"
                        fontSize={STYLE.annotationFontSize}
                        fill={seg.color}
                        fontWeight={600}
                    >
                        {`${seg.count} ${seg.label}`}
                    </text>
                )
            })}
        </g>
    )
}
