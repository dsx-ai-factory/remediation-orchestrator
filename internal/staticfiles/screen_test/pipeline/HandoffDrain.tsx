// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useState } from 'react'
import type { HandoffLayout } from './layout'
import { colors, handoffColor } from './style'
import type { HandoffMetrics, HandoffNode } from './types'
import { SvgWaffleChart } from './SvgWaffleChart'
import type { WaffleSegment, WaffleTooltipState } from './SvgWaffleChart'
import { ChartTooltip } from '../../components/charts/ChartTooltip'

type HandoffDrainProps = {
    handoff: HandoffNode
    metric?: HandoffMetrics
    layout: HandoffLayout
    nodeHrefFromHostname?: (hostname: string) => string
}

const STYLE = {
    cornerRadius: 10,
    strokeWidth: 1.5,
    stripeWidth: 8,
    paddingX: 20,
    titleOffsetY: 20,
    chartOffsetY: 22,
    chartBottomPadding: 8,
    reservationOffsetFromBottom: 6,
    titleFontSize: 14,
    countFontSize: 16,
    reservationFontSize: 9,
    emptyFontSize: 13,
}

export function HandoffDrain({
    handoff,
    metric,
    layout,
    nodeHrefFromHostname,
}: HandoffDrainProps) {
    const [tooltip, setTooltip] = useState<WaffleTooltipState | null>(null)

    const nodeIds = metric?.nodeIds ?? []
    const count = metric?.count ?? 0
    const clipId = `handoff-clip-${handoff.id}`
    const color = handoffColor[handoff.kind]
    const chartX = layout.x + STYLE.paddingX
    const chartY = layout.y + STYLE.chartOffsetY
    const chartWidth = Math.max(0, layout.width - STYLE.paddingX * 2)
    const chartHeight = Math.max(
        0,
        layout.height - STYLE.chartOffsetY - STYLE.chartBottomPadding
    )
    const hasChartArea = chartWidth > 0 && chartHeight > 0
    const segments: WaffleSegment[] = [
        {
            count: nodeIds.length,
            color,
            label: handoff.label,
            hostnames: nodeIds,
        },
    ]

    return (
        <g aria-label={`handoff ${handoff.label}`}>
            <defs>
                <clipPath id={clipId}>
                    <rect
                        x={layout.x}
                        y={layout.y}
                        width={layout.width}
                        height={layout.height}
                        rx={STYLE.cornerRadius}
                        ry={STYLE.cornerRadius}
                    />
                </clipPath>
            </defs>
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
            <rect
                x={layout.x}
                y={layout.y}
                width={STYLE.stripeWidth}
                height={layout.height}
                fill={color}
                clipPath={`url(#${clipId})`}
            />
            <text
                x={layout.x + STYLE.paddingX}
                y={layout.y + STYLE.titleOffsetY}
                fontSize={STYLE.titleFontSize}
                fontWeight={600}
                fill={colors.text}
            >
                {handoff.label}
            </text>
            <text
                x={layout.x + layout.width - STYLE.paddingX}
                y={layout.y + STYLE.titleOffsetY}
                textAnchor="end"
                fontSize={STYLE.countFontSize}
                fontWeight={700}
                fill={colors.text}
            >
                {count}
            </text>
            {nodeIds.length === 0 || !hasChartArea ? (
                <text
                    x={chartX + chartWidth / 2}
                    y={chartY + chartHeight / 2}
                    textAnchor="middle"
                    dominantBaseline="middle"
                    fontSize={STYLE.emptyFontSize}
                    fill={colors.textMuted}
                >
                    {'—'}
                </text>
            ) : (
                <SvgWaffleChart
                    x={chartX}
                    y={chartY}
                    width={chartWidth}
                    height={chartHeight}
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
            {handoff.reservationName && (
                <text
                    x={layout.x + STYLE.paddingX}
                    y={
                        layout.y +
                        layout.height -
                        STYLE.reservationOffsetFromBottom
                    }
                    fontSize={STYLE.reservationFontSize}
                    fill={colors.textMuted}
                    textLength={layout.width - STYLE.paddingX * 2}
                    lengthAdjust="spacingAndGlyphs"
                >
                    {handoff.reservationName}
                </text>
            )}
        </g>
    )
}
