// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeAll,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import {
    calculateTimelineMarkerPositions,
    registerTimelineEvent,
    resolveTimelineEventColor,
    timelineEventColorVariable,
} from './timeline_event'

import registerTinyTimeline from './tiny_timeline'
import registerExpandedTimeline from './expanded_timeline'

beforeAll(() => {
    registerTimelineEvent()
    registerTinyTimeline()
    registerExpandedTimeline()
})

beforeEach(() => {
    jest.useFakeTimers()
    document.body.innerHTML = ''
    Object.defineProperty(HTMLCanvasElement.prototype, 'getContext', {
        configurable: true,
        value: jest.fn(function getContext() {
            return Object.fromEntries(
                [
                    'clearRect',
                    'save',
                    'scale',
                    'beginPath',
                    'moveTo',
                    'lineTo',
                    'stroke',
                    'restore',
                    'translate',
                    'arc',
                    'closePath',
                    'rect',
                    'fill',
                ].map(function canvasMethod(name) {
                    return [name, jest.fn()]
                })
            )
        }),
    })
    Object.defineProperty(globalThis, 'ResizeObserver', {
        configurable: true,
        value: jest.fn(function ResizeObserver() {
            return {
                observe: jest.fn(),
                disconnect: jest.fn(),
                unobserve: jest.fn(),
            }
        }),
    })
})

afterEach(() => {
    document.body.replaceChildren()
    jest.clearAllTimers()
    jest.useRealTimers()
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

function renderOrderingTimeline(
    tag: string,
    events: { eventType: string; timestamp: string; eventId?: string }[]
): HTMLElement {
    const timeline = document.createElement(tag)
    for (const { eventType, timestamp, eventId } of events) {
        const element = document.createElement('timeline-event')
        element.setAttribute('event-type', eventType)
        element.setAttribute('timestamp', timestamp)
        if (eventId !== undefined) element.setAttribute('event-id', eventId)
        timeline.appendChild(element)
    }
    document.body.appendChild(timeline)
    return timeline
}

function orderedEventTypes(timeline: HTMLElement): string[] {
    const component = timeline as unknown as {
        _events: { eventType: string }[]
    }
    return component._events.map(function readEventType(event) {
        return event.eventType
    })
}

describe.each(['tiny-timeline', 'expanded-timeline'])(
    '%s event ordering',
    (tag) => {
        const timestamp = '2026-01-02T03:04:05Z'

        test.each([
            {
                name: 'orders by timestamp before event ID',
                events: [
                    {
                        eventType: 'LATEST',
                        timestamp: '2026-01-03T00:00:00Z',
                        eventId: '1',
                    },
                    {
                        eventType: 'OLDEST',
                        timestamp: '2026-01-01T00:00:00Z',
                        eventId: '3',
                    },
                    {
                        eventType: 'MIDDLE',
                        timestamp: '2026-01-02T00:00:00Z',
                        eventId: '2',
                    },
                ],
                expected: ['OLDEST', 'MIDDLE', 'LATEST'],
            },
            {
                name: 'breaks timestamp ties using numeric event IDs',
                events: [
                    { eventType: 'LATER', timestamp, eventId: '10' },
                    { eventType: 'EARLIER', timestamp, eventId: '2' },
                ],
                expected: ['EARLIER', 'LATER'],
            },
            {
                name: 'preserves IDs beyond the safe integer range',
                events: [
                    {
                        eventType: 'LATER',
                        timestamp,
                        eventId: '9007199254740993',
                    },
                    {
                        eventType: 'EARLIER',
                        timestamp,
                        eventId: '9007199254740992',
                    },
                ],
                expected: ['EARLIER', 'LATER'],
            },
            {
                name: 'uses IDs when fractional timestamps truncate to the same millisecond',
                events: [
                    {
                        eventType: 'LATEST',
                        timestamp: '2026-01-02T03:04:05.0000003Z',
                        eventId: '3',
                    },
                    {
                        eventType: 'OLDEST',
                        timestamp: '2026-01-02T03:04:05.0000001Z',
                        eventId: '1',
                    },
                    {
                        eventType: 'MIDDLE',
                        timestamp: '2026-01-02T03:04:05.0000002Z',
                        eventId: '2',
                    },
                ],
                expected: ['OLDEST', 'MIDDLE', 'LATEST'],
            },
            {
                name: 'keeps input order for tied events without IDs',
                events: [
                    { eventType: 'FIRST', timestamp },
                    { eventType: 'SECOND', timestamp },
                ],
                expected: ['FIRST', 'SECOND'],
            },
            {
                name: 'keeps unidentified events stable before numbered events in a tie',
                events: [
                    { eventType: 'LATER', timestamp, eventId: '10' },
                    { eventType: 'FIRST_UNKNOWN', timestamp },
                    { eventType: 'EARLIER', timestamp, eventId: '2' },
                    { eventType: 'SECOND_UNKNOWN', timestamp },
                ],
                expected: [
                    'FIRST_UNKNOWN',
                    'SECOND_UNKNOWN',
                    'EARLIER',
                    'LATER',
                ],
            },
        ])('$name', ({ events, expected }) => {
            const timeline = renderOrderingTimeline(tag, events)
            expect(orderedEventTypes(timeline)).toEqual(expected)
        })

        test('reorders when an event ID changes', async () => {
            const timeline = renderOrderingTimeline(tag, [
                { eventType: 'CHANGED', timestamp, eventId: '2' },
                { eventType: 'UNCHANGED', timestamp, eventId: '1' },
            ])
            expect(orderedEventTypes(timeline)).toEqual([
                'UNCHANGED',
                'CHANGED',
            ])

            timeline
                .querySelector('timeline-event')!
                .setAttribute('event-id', '0')
            await Promise.resolve()

            expect(orderedEventTypes(timeline)).toEqual([
                'CHANGED',
                'UNCHANGED',
            ])
        })
    }
)
