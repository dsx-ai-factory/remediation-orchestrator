// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { ElementsTagColor } from './types'
import {
    calculateTimelineMarkerPositions,
    displayTimelineEventPopover,
    registerTimelineEvent,
    removeTimelineEventPopover,
    removeUnpinnedTimelineEventPopovers,
    resolveTimelineEventColor,
    type TimelineEventPopover,
} from './timeline_event'

// Type definitions
interface TimelineEventData {
    element: Element
    timestamp: Date
    eventType: string | null
    status: string
    color: ElementsTagColor
    popoverContent: string // HTML content from the timeline-event element's innerHTML
}

type TimelineDot = HTMLElement & {
    _timelineEvent?: TimelineEventData
    _originalZIndex?: string
}

type TimelinePopover = TimelineEventPopover & {
    _associatedDot?: TimelineDot
}

type TimelineBounds = {
    start: Date
    end: Date
    // Small labels displayed below the timeline axis line
    startLabel: string
    endLabel: string | null
}

// tiny-timeline component
class TinyTimeline extends HTMLElement {
    private _events: TimelineEventData[] = []
    private _rendered = false
    private _isRendering = false
    private _pinnedPopover: TimelinePopover | null = null
    private _observer?: MutationObserver

    constructor() {
        super()
        this._events = []
        this._rendered = false
        this._isRendering = false
        this._pinnedPopover = null
    }

    connectedCallback(): void {
        if (!this._rendered) {
            // Set fixed dimensions
            this.className = 'inline-block relative w-[140px] h-[40px]'

            // Initial render
            this.collectEvents()
            this.render()
            this._rendered = true

            // Watch for changes
            this.observeChanges()
        }
    }

    disconnectedCallback(): void {
        if (this._observer) {
            this._observer.disconnect()
        }
        this.removePopover(true)
    }

    private observeChanges(): void {
        this._observer = new MutationObserver((mutations: MutationRecord[]) => {
            // Ignore mutations if we're currently rendering
            if (this._isRendering) return

            // Only re-render if timeline-event elements were added/removed/changed
            let shouldRerender = false

            for (const mutation of mutations) {
                if (mutation.type === 'childList') {
                    // Check if timeline-event elements were added or removed
                    const hasTimelineChanges =
                        Array.from(mutation.addedNodes).some((node) => {
                            return node.nodeName === 'TIMELINE-EVENT'
                        }) ||
                        Array.from(mutation.removedNodes).some((node) => {
                            return node.nodeName === 'TIMELINE-EVENT'
                        })

                    if (hasTimelineChanges) {
                        shouldRerender = true
                        break
                    }
                } else if (
                    mutation.type === 'attributes' &&
                    mutation.target instanceof Element &&
                    mutation.target.matches('timeline-event, tiny-timeline')
                ) {
                    // Timeline event attributes changed
                    shouldRerender = true
                    break
                }
            }

            if (shouldRerender) {
                this.collectEvents()
                this.render()
            }
        })

        this._observer.observe(this, {
            childList: true,
            subtree: true,
            attributes: true,
            attributeFilter: [
                'timestamp',
                'event-type',
                'color',
                'status',
                'start-time',
                'end-time',
            ],
            characterData: true, // Watch for text content changes inside timeline-event
        })
    }

    private collectEvents(): void {
        const eventElements = this.querySelectorAll(
            ':scope > timeline-event:not([renderer])'
        )
        this._events = Array.from(eventElements)
            .map((el) => {
                const timestampStr = el.getAttribute('timestamp')
                const timestamp = timestampStr
                    ? new Date(timestampStr)
                    : new Date()

                return {
                    element: el,
                    timestamp: timestamp,
                    eventType: el.getAttribute('event-type'),
                    status: el.getAttribute('status') || '',
                    color: resolveTimelineEventColor(el),
                    // Use innerHTML as popover content - allows consumer to provide custom HTML
                    popoverContent: el.innerHTML.trim(),
                }
            })
            .filter((e) => {
                return !isNaN(e.timestamp.getTime())
            })

        // Sort by timestamp
        this._events.sort((a, b) => {
            return a.timestamp.getTime() - b.timestamp.getTime()
        })
    }

    render(): void {
        // Prevent re-entrant rendering
        if (this._isRendering) return
        this._isRendering = true

        // Temporarily disconnect observer
        if (this._observer) {
            this._observer.disconnect()
        }

        // Clear existing visual elements (but keep timeline-event elements)
        const existingElements = this.querySelectorAll(
            '.timeline-line, .timeline-dot, .timeline-marker, .timeline-empty, .timeline-duration'
        )
        existingElements.forEach((el) => {
            return el.remove()
        })

        if (this._events.length === 0) {
            const emptySpan = document.createElement('span')
            emptySpan.className = 'timeline-empty text-xs'
            emptySpan.style.color = 'var(--nve-sys-text-muted-color)'
            emptySpan.textContent = 'No events'
            this.appendChild(emptySpan)

            // Re-enable rendering and observer
            this._isRendering = false
            this.observeChanges()
            return
        }

        const bounds = this.computeTimelineBounds()
        this.renderTimelineAxis(bounds)

        // Calculate raw positions for all events
        const timeRange = Math.max(
            1,
            bounds.end.getTime() - bounds.start.getTime()
        )
        const rawPositions = this._events.map((event): number => {
            const position =
                ((event.timestamp.getTime() - bounds.start.getTime()) /
                    timeRange) *
                100
            return Math.max(0, Math.min(100, position))
        })

        // Adjust positions to prevent more than 50% dot overlap
        const TIMELINE_WIDTH = 140 // pixels, matches the w-[140px] class
        const adjustedPositions = calculateTimelineMarkerPositions(
            rawPositions,
            TIMELINE_WIDTH
        )

        // Create dots for each event
        this._events.forEach((event, index) => {
            const dot = document.createElement('timeline-event') as TimelineDot
            dot.setAttribute('color', event.color)
            dot.setAttribute('event-type', event.eventType || '')
            dot.setAttribute('renderer', 'dot')
            dot.classList.add('timeline-dot', 'absolute', 'cursor-pointer')

            // Use adjusted position to prevent excessive overlap
            const position = adjustedPositions[index]

            dot.style.left = `${position}%`
            dot.style.top = '12px'
            dot.style.transform = 'translate(-50%, -50%)'
            dot.style.zIndex = String(index + 1)

            // Store event data on the element
            dot._timelineEvent = event
            dot._originalZIndex = String(index + 1)

            // Add hover effects
            dot.addEventListener('mouseenter', (e: MouseEvent) => {
                e.stopPropagation()
                // Don't show hover popover if we have a pinned one
                if (this._pinnedPopover) return

                dot.classList.add('w-4', 'h-4')
                dot.classList.remove('w-3', 'h-3')
                dot.style.zIndex = '100'
                this.displayPopover(event, dot, false)
            })

            dot.addEventListener('mouseleave', (e: MouseEvent) => {
                e.stopPropagation()
                // Don't hide if this is the pinned popover
                if (this._pinnedPopover?._associatedDot === dot) return

                dot.classList.add('w-3', 'h-3')
                dot.classList.remove('w-4', 'h-4')
                dot.style.zIndex = dot._originalZIndex || '1'
                this.removePopover(false)
            })

            // Click to pin/unpin popover
            dot.addEventListener('click', (e: MouseEvent) => {
                e.stopPropagation()
                e.preventDefault()

                // If clicking the dot that has the pinned popover, unpin it
                if (this._pinnedPopover?._associatedDot === dot) {
                    this.removePopover(true)
                    dot.classList.add('w-3', 'h-3')
                    dot.classList.remove('w-4', 'h-4')
                    dot.style.zIndex = dot._originalZIndex || '1'
                } else {
                    // First, hide any hover popovers to prevent duplicates
                    this.removePopover(false)

                    // Unpin any existing popover
                    if (this._pinnedPopover) {
                        const prevDot = this._pinnedPopover._associatedDot
                        this.removePopover(true)
                        // Reset the previously pinned dot
                        if (prevDot) {
                            prevDot.classList.add('w-3', 'h-3')
                            prevDot.classList.remove('w-4', 'h-4')
                            prevDot.style.zIndex =
                                prevDot._originalZIndex || '1'
                        }
                    }

                    // Pin this popover
                    dot.classList.add('w-4', 'h-4')
                    dot.classList.remove('w-3', 'h-3')
                    dot.style.zIndex = '100'
                    this.displayPopover(event, dot, true)
                }
            })

            this.appendChild(dot)
        })

        // Re-enable rendering and observer
        this._isRendering = false
        this.observeChanges()
    }

    private formatDuration(milliseconds: number): string {
        const seconds = Math.floor(milliseconds / 1000)
        const minutes = Math.floor(seconds / 60)
        const hours = Math.floor(minutes / 60)
        const days = Math.floor(hours / 24)
        const weeks = Math.floor(days / 7)

        if (milliseconds < 1000) {
            return `${milliseconds}ms`
        } else if (seconds < 60) {
            return `${seconds}s`
        } else if (minutes < 60) {
            const s = seconds % 60
            return s === 0 ? `${minutes}m` : `${minutes}m ${s}s`
        } else if (hours < 24) {
            const m = minutes % 60
            return m === 0 ? `${hours}h` : `${hours}h ${m}m`
        } else if (days < 7) {
            const h = hours % 24
            return h === 0 ? `${days}d` : `${days}d ${h}h`
        } else {
            const d = days % 7
            return d === 0 ? `${weeks}w` : `${weeks}w ${d}d`
        }
    }

    // Computes the timeline bounds and display labels.
    // Uses the `start-time` and `end-time` attributes, if specified (RFC3339 format).
    // Defaults to the first event's timestamp and the current time.
    private computeTimelineBounds(): TimelineBounds {
        const firstEvent = this._events[0]
        const lastEvent = this._events[this._events.length - 1]
        const now = Date.now()

        const startAttr = this.getAttribute('start-time')
        const endAttr = this.getAttribute('end-time')
        const start = startAttr ? new Date(startAttr) : firstEvent.timestamp
        const end = endAttr ? new Date(endAttr) : new Date(now)

        const startLabel = `${this.formatDuration(now - start.getTime())} ago`

        // If end-time explicitly set, show +duration; otherwise show "X ago" for last event
        let endLabel: string | null
        if (endAttr) {
            const duration = end.getTime() - start.getTime()
            endLabel = duration > 0 ? `+${this.formatDuration(duration)}` : null
        } else {
            endLabel = `${this.formatDuration(now - lastEvent.timestamp.getTime())} ago`
        }

        return { start, end, startLabel, endLabel }
    }

    private renderTimelineAxis(bounds: TimelineBounds): void {
        const line = document.createElement('div')
        line.className =
            'timeline-line absolute left-0 right-0 h-[2px] pointer-events-none'
        line.style.top = '12px'
        line.style.backgroundColor = 'var(--nve-ref-border-color-muted)'
        this.appendChild(line)

        const startLabel = document.createElement('div')
        startLabel.className =
            'timeline-duration absolute left-0 bottom-[2px] text-[10px] whitespace-nowrap pointer-events-none'
        startLabel.style.color = 'var(--nve-sys-text-muted-color)'
        startLabel.textContent = bounds.startLabel
        this.appendChild(startLabel)

        if (bounds.endLabel) {
            const endLabel = document.createElement('div')
            endLabel.className =
                'timeline-duration absolute right-0 bottom-[2px] text-[10px] whitespace-nowrap pointer-events-none'
            endLabel.style.color = 'var(--nve-sys-text-muted-color)'
            endLabel.textContent = bounds.endLabel
            this.appendChild(endLabel)
        }

        // Vertical ticks marking the start and end of the timeline
        const markerStyle = `
            top: 12px;
            transform: translateY(-50%);
            background-color: var(--nve-sys-text-muted-color);
        `
        const startMarker = document.createElement('div')
        startMarker.className =
            'timeline-marker absolute left-0 w-[2px] h-[10px] opacity-50 pointer-events-none'
        startMarker.style.cssText = markerStyle
        this.appendChild(startMarker)

        const endMarker = document.createElement('div')
        endMarker.className =
            'timeline-marker absolute right-0 w-[2px] h-[10px] opacity-50 pointer-events-none'
        endMarker.style.cssText = markerStyle
        this.appendChild(endMarker)
    }

    private displayPopover(
        event: TimelineEventData,
        dot: TimelineDot,
        isPinned = false
    ): void {
        const popover = displayTimelineEventPopover(event, dot, {
            pinned: isPinned,
            onClose: () => {
                dot.classList.add('w-3', 'h-3')
                dot.classList.remove('w-4', 'h-4')
                dot.style.zIndex = dot._originalZIndex || '1'
                this._pinnedPopover = null
            },
        }) as TimelinePopover
        popover._associatedDot = dot
        if (isPinned) this._pinnedPopover = popover
    }

    private removePopover(includePinned = false): void {
        if (includePinned && this._pinnedPopover) {
            removeTimelineEventPopover(this._pinnedPopover)
            this._pinnedPopover = null
        }
        removeUnpinnedTimelineEventPopovers()
    }
}

export default function () {
    customElements.define('tiny-timeline', TinyTimeline)
    registerTimelineEvent()
}
