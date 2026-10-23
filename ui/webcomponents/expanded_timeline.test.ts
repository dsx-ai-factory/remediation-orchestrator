// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    beforeAll,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import registerExpandedTimeline from './expanded_timeline'

beforeAll(() => {
    if (!customElements.get('expanded-timeline')) {
        registerExpandedTimeline()
    }
})

beforeEach(() => {
    document.body.innerHTML = ''
    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
        configurable: true,
        value: jest.fn(function getContext() {
            return null
        }),
    })
})

function renderTimeline(): HTMLElement {
    const timeline = document.createElement('expanded-timeline')
    const event = document.createElement('timeline-event')
    event.setAttribute('timestamp', '2026-01-02T03:04:05Z')
    event.setAttribute('event-type', 'ASSIGNED_TO_PROVIDER')
    event.setAttribute('owner', 'provider')
    timeline.appendChild(event)
    document.body.appendChild(timeline)
    return timeline
}

function providerLane(timeline: HTMLElement): HTMLElement {
    const lanes = Array.from(
        timeline.querySelectorAll<HTMLElement>('.timeline-lane')
    )
    const lane = lanes.find(function hasProviderLabel(candidate) {
        return candidate.textContent?.trim() === 'Provider'
    })
    expect(lane).toBeDefined()
    return lane!
}

describe('expanded-timeline provider lane', () => {
    test('provider events use the provider lane', () => {
        const timeline = renderTimeline()
        const lane = providerLane(timeline)
        const event = timeline.querySelector('timeline-event')!

        expect(lane.dataset.laneId).toBe('provider')
        expect(lane.textContent?.trim()).toBe('Provider')
        expect(event.getAttribute('owner')).toBe('provider')
    })

    test('non-provider lane identities remain unchanged', () => {
        const timeline = renderTimeline()
        const lanes = Array.from(
            timeline.querySelectorAll<HTMLElement>('.timeline-lane')
        )

        expect(
            lanes.map(function laneId(lane) {
                return lane.dataset.laneId
            })
        ).toEqual(['automation', 'provider', 'operator', 'engineer'])
    })

    test('provider events use the provider lane for hit testing', () => {
        const timeline = renderTimeline()
        const canvas = document.createElement('canvas')
        canvas.width = 1000
        canvas.height = 200
        Object.defineProperty(window, 'devicePixelRatio', {
            configurable: true,
            value: 1,
        })

        const component = timeline as unknown as {
            findEventAtPosition: (
                x: number,
                y: number,
                canvas: HTMLCanvasElement
            ) => number
        }
        expect(component.findEventAtPosition(500, 77, canvas)).toBe(0)
        expect(component.findEventAtPosition(500, 31, canvas)).toBe(-1)
    })
})
