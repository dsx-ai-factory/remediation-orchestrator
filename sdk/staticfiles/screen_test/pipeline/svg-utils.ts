// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { Point } from './layout'

export function buildPolylinePath(waypoints: Point[]): string {
    if (waypoints.length === 0) {
        return ''
    }
    const [first, ...rest] = waypoints
    const segments = rest.map(function appendSegment(point) {
        return `L ${point.x} ${point.y}`
    })
    return `M ${first.x} ${first.y} ${segments.join(' ')}`
}
