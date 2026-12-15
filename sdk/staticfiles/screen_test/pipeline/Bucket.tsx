// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { bucketLabelStyle, type BucketLayout } from './layout'
import { colors } from './style'

type BucketProps = {
    layout: BucketLayout
}

const STYLE = {
    cornerRadius: 14,
    strokeWidth: 1.5,
    dashArray: '6 6',
    opacity: 0.6,
}

export function Bucket({ layout }: BucketProps) {
    return (
        <g aria-label={`bucket ${layout.roleId}`}>
            <title>{layout.label}</title>
            <rect
                x={layout.x}
                y={layout.y}
                width={layout.width}
                height={layout.height}
                rx={STYLE.cornerRadius}
                ry={STYLE.cornerRadius}
                fill={colors.surface1}
                stroke={colors.border}
                strokeDasharray={STYLE.dashArray}
                strokeWidth={STYLE.strokeWidth}
                opacity={STYLE.opacity}
            />
            <text
                x={layout.x + bucketLabelStyle.offsetX}
                y={layout.y + bucketLabelStyle.offsetY}
                fontSize={bucketLabelStyle.fontSize}
                fontWeight={bucketLabelStyle.fontWeight}
                fill={colors.textMuted}
            >
                {layout.roleLabel}
            </text>
        </g>
    )
}
