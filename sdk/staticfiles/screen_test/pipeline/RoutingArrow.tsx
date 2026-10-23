// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
