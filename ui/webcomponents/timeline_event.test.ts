// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { beforeAll, beforeEach, describe, expect, test } from '@jest/globals'
import {
    calculateTimelineMarkerPositions,
    registerTimelineEvent,
    resolveTimelineEventColor,
    timelineEventColorVariable,
} from './timeline_event'

beforeAll(() => {
    registerTimelineEvent()
})

beforeEach(() => {
    document.body.innerHTML = ''
})

function renderDot(eventType: string, color?: string): HTMLElement {
    const event = document.createElement('timeline-event')
    event.setAttribute('event-type', eventType)
    event.setAttribute('renderer', 'dot')
    if (color) event.setAttribute('color', color)
    document.body.appendChild(event)
    return event
}

describe('timeline event colors', () => {
    test('uses the node-history color and timeline dot shape', () => {
        const event = renderDot('DIAGNOSED')

        expect(event.dataset.color).toBe('purple-violet')
        expect(event.style.backgroundColor).toBe(
            timelineEventColorVariable('purple-violet')
        )
        expect(event.classList.contains('h-3')).toBe(true)
        expect(event.classList.contains('w-3')).toBe(true)
        expect(event.classList.contains('rounded-full')).toBe(true)
        expect(event.style.border).toBe(
            '1.5px solid var(--nve-ref-border-color-muted)'
        )
        expect(event.style.boxShadow).toBe('var(--nve-ref-shadow-200)')
    })

    test('keeps an explicit timeline color', () => {
        const event = renderDot('DIAGNOSED', 'teal-cyan')

        expect(resolveTimelineEventColor(event)).toBe('teal-cyan')
        expect(event.dataset.color).toBe('teal-cyan')
    })

    test('uses the neutral timeline color for an unknown event type', () => {
        const event = renderDot('CUSTOM_EVENT')

        expect(resolveTimelineEventColor(event)).toBe('gray-slate')
        expect(event.dataset.color).toBe('gray-slate')
    })
})

describe('timeline marker layout', () => {
    test('spreads crowded markers while preserving their order', () => {
        const positions = calculateTimelineMarkerPositions(
            [95, 95.2, 95.4, 95.6],
            1000,
            24
        )
        const pixelPositions = positions.map(
            function convertToPixels(position) {
                return (position / 100) * 1000
            }
        )

        for (let index = 1; index < pixelPositions.length; index += 1) {
            expect(
                pixelPositions[index] - pixelPositions[index - 1]
            ).toBeCloseTo(24)
        }
        expect(pixelPositions[pixelPositions.length - 1]).toBeLessThanOrEqual(
            1000
        )
    })
})

describe('timeline event hover popover', () => {
    test('shows monitor-style event details on hover', () => {
        const event = renderDot('DIAGNOSED')
        event.setAttribute('popover-trigger', 'hover')
        event.setAttribute('timestamp', '2026-08-27T10:00:00Z')
        event.innerHTML = '<div>Hostname: test-node</div>'

        event.dispatchEvent(new MouseEvent('mouseenter'))

        const popover = document.body.querySelector<HTMLElement>(
            '[data-testid="timeline-event-popover"]'
        )
        expect(popover).not.toBeNull()
        expect(popover?.textContent).toContain('Diagnosed')
        expect(popover?.textContent).toContain('Hostname: test-node')
        expect(
            popover?.querySelector('time-renderer')?.getAttribute('timestamp')
        ).toBe('2026-08-27T10:00:00.000Z')

        event.dispatchEvent(new MouseEvent('mouseleave'))
        expect(
            document.body.querySelector(
                '[data-testid="timeline-event-popover"]'
            )
        ).toBeNull()
    })
})
