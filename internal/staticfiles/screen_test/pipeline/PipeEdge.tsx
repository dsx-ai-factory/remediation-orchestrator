// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { EdgeLayout } from './layout'
import { pipeStyle } from './style'
import { buildPolylinePath } from './svg-utils'

type PipeProps = {
    layout: EdgeLayout
}

const LABEL_OFFSET_FROM_PIPE = 14
const LABEL_COUNT_FONT_SIZE = 16
const LABEL_ANNOTATION_FONT_SIZE = 11
const LABEL_LINE_GAP = 4

function pipeBodyWidth(weight: number) {
    return (
        pipeStyle.minStroke +
        weight * (pipeStyle.maxStroke - pipeStyle.minStroke)
    )
}

export function PipeBody({ layout }: PipeProps) {
    const bodyWidth = pipeBodyWidth(layout.runningWeight)
    const hasFlow = layout.runningCount > 0
    const stroke = hasFlow ? pipeStyle.fluidColor : pipeStyle.bodyColor
    return (
        <g aria-label={`edge ${layout.edgeId}`}>
            <path
                d={buildPolylinePath(layout.waypoints)}
                fill="none"
                stroke={stroke}
                strokeWidth={bodyWidth}
                strokeLinecap="round"
                strokeLinejoin="round"
                opacity={hasFlow ? pipeStyle.fluidOpacity : 1}
            />
        </g>
    )
}

export function PipeLabel({ layout }: PipeProps) {
    const bodyWidth = pipeBodyWidth(layout.runningWeight)
    const gap = bodyWidth / 2 + LABEL_OFFSET_FROM_PIPE
    const anchorX = layout.labelAnchor.x
    const totalHeight =
        LABEL_COUNT_FONT_SIZE + LABEL_LINE_GAP + LABEL_ANNOTATION_FONT_SIZE
    const line1Y =
        layout.labelAnchor.y - gap - totalHeight + LABEL_COUNT_FONT_SIZE
    const line2Y = line1Y + LABEL_LINE_GAP + LABEL_ANNOTATION_FONT_SIZE

    return (
        <g aria-label={`edge ${layout.edgeId} label`}>
            <text
                x={anchorX}
                y={line1Y}
                textAnchor="middle"
                fontSize={LABEL_COUNT_FONT_SIZE}
                fontWeight={600}
                fill={pipeStyle.countFill}
            >
                {layout.runningCount} running
            </text>
            <text
                x={anchorX}
                y={line2Y}
                textAnchor="middle"
                fontSize={LABEL_ANNOTATION_FONT_SIZE}
                fill={pipeStyle.annotationFill}
            >
                nodes in {layout.fromPhaseLabel}
            </text>
        </g>
    )
}
