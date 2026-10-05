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
import registerTinyTimeline from './tiny_timeline'

beforeAll(() => {
    registerTinyTimeline()
})

beforeEach(() => {
    document.body.innerHTML = ''
})

function appendEvent(
    timeline: HTMLElement,
    timestamp: string,
    eventType: string
): void {
    const event = document.createElement('timeline-event')
    event.setAttribute('event-type', eventType)
    event.setAttribute('timestamp', timestamp)
    event.innerHTML = '<div>Hostname: test-node</div>'
    timeline.appendChild(event)
}

describe('tiny timeline event markers', () => {
    test('renders one colored dot for each event', () => {
        const timeline = document.createElement('tiny-timeline')
        appendEvent(timeline, '2026-08-27T10:00:00Z', 'ENTERED_BREAKFIX')
        appendEvent(timeline, '2026-08-27T10:01:00Z', 'VALIDATION')
        appendEvent(timeline, '2026-08-27T10:02:00Z', 'REPAIR')
        document.body.appendChild(timeline)

        const dots = timeline.querySelectorAll<HTMLElement>('.timeline-dot')
        expect(dots).toHaveLength(3)
        expect(
            Array.from(dots, function readDotColor(dot) {
                return dot.style.backgroundColor
            })
        ).toEqual([
            'var(--nve-ref-color-yellow-amber-900)',
            'var(--nve-ref-color-lime-pear-900)',
            'var(--nve-ref-color-yellow-nova-900)',
        ])
    })

    test('keeps the shared popover open when a dot is pinned', () => {
        const timeline = document.createElement('tiny-timeline')
        appendEvent(timeline, '2026-08-27T10:00:00Z', 'DIAGNOSED')
        document.body.appendChild(timeline)
        const dot = timeline.querySelector<HTMLElement>('.timeline-dot')
        expect(dot).not.toBeNull()

        dot?.dispatchEvent(new MouseEvent('mouseenter'))
        let popover = document.body.querySelector<HTMLElement>(
            '[data-testid="timeline-event-popover"]'
        )
        expect(popover?.textContent).toContain('Diagnosed')
        expect(popover?.textContent).toContain('Hostname: test-node')

        dot?.click()
        dot?.dispatchEvent(new MouseEvent('mouseleave'))
        popover = document.body.querySelector<HTMLElement>(
            '[data-testid="timeline-event-popover"]'
        )
        expect(popover?.dataset.pinned).toBe('true')
        expect(
            popover?.querySelector('[aria-label="Close event details"]')
        ).not.toBeNull()
    })
})
