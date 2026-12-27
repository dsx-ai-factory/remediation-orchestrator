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

let measureContext: CanvasRenderingContext2D | null = null

// measureTextWidth returns the advance width of text drawn in font, a CSS
// font shorthand such as '600 16px "Inter", sans-serif'
export function measureTextWidth(text: string, font: string): number {
    measureContext ??= document.createElement('canvas').getContext('2d')
    if (!measureContext) {
        throw new Error('canvas 2d context unavailable')
    }
    measureContext.font = font
    return measureContext.measureText(text).width
}
