// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { BucketLayout } from './layout'
import { colors } from './style'

type BucketProps = {
    layout: BucketLayout
}

const STYLE = {
    cornerRadius: 14,
    strokeWidth: 1.5,
    dashArray: '6 6',
    opacity: 0.6,
    labelOffsetX: 16,
    labelOffsetY: 22,
    labelFontSize: 12,
}

export function Bucket({ layout }: BucketProps) {
    return (
        <g aria-label={`bucket ${layout.reservationName}`}>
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
                x={layout.x + STYLE.labelOffsetX}
                y={layout.y + STYLE.labelOffsetY}
                fontSize={STYLE.labelFontSize}
                fill={colors.textMuted}
            >
                {layout.reservationName}
            </text>
        </g>
    )
}
