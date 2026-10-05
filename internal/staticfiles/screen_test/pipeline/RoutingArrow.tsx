// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { RoutingArrowLayout } from './layout'
import { routingColor, routingStyle } from './style'
import { buildPolylinePath } from './svg-utils'

type RoutingArrowProps = {
    layout: RoutingArrowLayout
}

export function RoutingArrow({ layout }: RoutingArrowProps) {
    const path = buildPolylinePath(layout.waypoints)
    return (
        <g aria-label={`routing ${layout.id}`}>
            <path
                d={path}
                fill="none"
                stroke={routingColor[layout.kind]}
                strokeWidth={routingStyle.strokeWidth}
                strokeDasharray={routingStyle.dashArray}
                strokeLinejoin="round"
                strokeLinecap="round"
                markerEnd={
                    layout.hasArrowhead
                        ? `url(#routing-arrow-${layout.kind})`
                        : undefined
                }
                opacity={routingStyle.opacity}
            />
        </g>
    )
}
