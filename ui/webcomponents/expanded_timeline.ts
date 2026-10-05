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
import { resolveTimelineEventColor } from './timeline_event'

// Type definitions for expanded timeline
interface ExpandedTimelineEvent {
    timestamp: Date
    eventType: string
    owner: string
    details: string
    tags: Record<string, string>
    color: ElementsTagColor
}

interface TimelineLane {
    id: string
    label: string
    color: string
    order: number
}

class ExpandedTimeline extends HTMLElement {
    private _events: ExpandedTimelineEvent[] = []
    private _lanes: TimelineLane[] = []
    private _rendered = false
    private _isRendering = false
    private _observer?: MutationObserver

    constructor() {
        super()
        this._events = []
        this._lanes = []
        this._rendered = false
        this._isRendering = false
    }

    private getDefaultLanes(): TimelineLane[] {
        // Colors are CSS variable names (without var() wrapper)
        // Corresponds to NVE Elements color tokens from GetEventTypeBadgeColor in history/ui.go
        return [
            {
                id: 'automation',
                label: 'Automation',
                color: '--nve-ref-color-purple-violet-1100',
                order: 0,
            },
            {
                id: 'provider',
                label: 'Provider',
                color: '--nve-ref-color-teal-cyan-1100',
                order: 1,
            },
            {
                id: 'operator',
                label: 'Operator',
                color: '--nve-ref-color-blue-cobalt-1100',
                order: 2,
            },
            {
                id: 'engineer',
                label: 'Engineer',
                color: '--nve-ref-color-pink-rose-1100',
                order: 3,
            },
        ]
    }

    connectedCallback(): void {
        if (!this._rendered) {
            this._lanes = this.getDefaultLanes()
            this.style.cssText = `
                display: block;
                position: relative;
                width: 100%;
                height: 12rem;
            `

            this.collectEvents()
            this.render()
            this._rendered = true

            this.observeChanges()
        }
    }

    disconnectedCallback(): void {
        if (this._observer) {
            this._observer.disconnect()
        }
    }

    private observeChanges(): void {
        this._observer = new MutationObserver((mutations: MutationRecord[]) => {
            if (this._isRendering) return

            let shouldRerender = false
            for (const mutation of mutations) {
                if (mutation.type === 'childList') {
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
                    mutation.target.nodeName === 'TIMELINE-EVENT'
                ) {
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
                'owner',
                'details',
                'color',
            ],
        })
    }

    private collectEvents(): void {
        this._events = []
        const eventElements = this.querySelectorAll('timeline-event')

        eventElements.forEach((element) => {
            const timestamp = element.getAttribute('timestamp')
            const eventType = element.getAttribute('event-type')
            const owner = element.getAttribute('owner') || 'automation'
            const details = element.getAttribute('details') || ''
            const color = resolveTimelineEventColor(element)

            if (timestamp) {
                const event: ExpandedTimelineEvent = {
                    timestamp: new Date(timestamp),
                    eventType: eventType || 'UNKNOWN',
                    owner: owner,
                    details: details,
                    tags: this.parseDetailsToTags(details),
                    color: color,
                }
                this._events.push(event)
            }
        })

        this._events.sort((a, b) => {
            return a.timestamp.getTime() - b.timestamp.getTime()
        })
    }

    private parseDetailsToTags(details: string): Record<string, string> {
        const tags: Record<string, string> = {}
        if (!details || details === 'No additional details') return tags

        const pairs = details.split(', ')
        pairs.forEach((pair) => {
            const colonIndex = pair.indexOf(': ')
            if (colonIndex > 0) {
                const key = pair.substring(0, colonIndex).toLowerCase()
                const value = pair.substring(colonIndex + 2)
                tags[key] = value
            }
        })

        return tags
    }

    private getEventShape(event: ExpandedTimelineEvent): string {
        if (event.tags.ticket && event.tags.status) {
            const status = event.tags.status.toLowerCase()
            switch (status) {
                case 'open':
                    return 'circle'
                case 'in_progress':
                case 'assigned':
                    return 'diamond'
                case 'closed':
                    return 'square'
                default:
                    return 'circle'
            }
        }
        return 'circle'
    }

    render(): void {
        if (this._isRendering) return
        this._isRendering = true

        if (this._observer) {
            this._observer.disconnect()
        }

        const existingElements = this.querySelectorAll(
            '.timeline-lane, .timeline-event-visual, .timeline-transition, .timeline-axis, .ticket-bracket, canvas'
        )
        existingElements.forEach((el) => {
            return el.remove()
        })

        if (this._events.length === 0) {
            const emptySpan = document.createElement('span')
            emptySpan.setAttribute('nve-text', 'label')
            emptySpan.style.color = 'var(--nve-sys-text-muted-color)'
            emptySpan.textContent = 'No events'
            this.appendChild(emptySpan)

            this._isRendering = false
            this.observeChanges()
            return
        }

        const timelineContainer = document.createElement('div')
        timelineContainer.style.cssText = `
            position: relative;
            width: 100%;
            height: 100%;
            overflow: hidden;
            box-sizing: border-box;
        `
        this.appendChild(timelineContainer)

        this._lanes.forEach((lane, laneIndex) => {
            const laneElement = document.createElement('div')
            laneElement.classList.add('timeline-lane')
            laneElement.dataset.laneId = lane.id
            const topBottomMargin = 3
            const totalLaneSpace = 100 - topBottomMargin * 2
            const laneHeightPercent = totalLaneSpace / this._lanes.length
            const laneHeight = laneHeightPercent * 0.85
            const gapSize = laneHeightPercent * 0.15

            laneElement.style.cssText = `
                position: absolute;
                left: 100px;
                right: 8px;
                height: ${laneHeight}%;
                top: ${topBottomMargin + laneHeightPercent * laneIndex + gapSize / 2}%;
                z-index: 1;
                box-sizing: border-box;
                border-radius: var(--nve-ref-border-radius-sm);
                border: none;
                box-shadow: none;
                outline: none;
            `

            const label = document.createElement('div')
            label.setAttribute('nve-text', 'label')
            label.style.cssText = `
                position: absolute;
                width: 85px;
                left: -95px;
                top: 50%;
                transform: translateY(-50%);
                text-align: right;
                z-index: 10;
            `
            label.textContent = lane.label
            laneElement.appendChild(label)

            const background = document.createElement('div')
            // Use NVE Elements muted color pattern for lane backgrounds
            background.style.cssText = `
                position: absolute;
                left: 0;
                right: 0;
                top: 0;
                bottom: 0;
                background-color: color-mix(in oklab, var(${lane.color}) var(--nve-sys-contrast-mute-ratio), var(--nve-sys-contrast-mute-color));
                z-index: 1;
                border: none;
                box-shadow: none;
                border-radius: var(--nve-ref-border-radius-sm);
            `
            laneElement.appendChild(background)

            timelineContainer.appendChild(laneElement)
        })

        const canvas = document.createElement('canvas')
        canvas.style.cssText = `
            position: absolute;
            left: 100px;
            right: 8px;
            top: 0px;
            bottom: 0px;
            z-index: 10;
        `
        timelineContainer.appendChild(canvas)

        const resizeCanvas = () => {
            const container = canvas.parentElement
            if (!container) return

            const containerRect = container.getBoundingClientRect()
            const containerWidth = containerRect.width - 108
            const containerHeight = containerRect.height

            canvas.width = containerWidth * window.devicePixelRatio
            canvas.height = containerHeight * window.devicePixelRatio
            canvas.style.width = `${containerWidth}px`
            canvas.style.height = `${containerHeight}px`

            setTimeout(() => {
                return this.drawEventsOnCanvas(canvas)
            }, 0)
        }

        resizeCanvas()

        const ctx = canvas.getContext('2d')
        if (!ctx) return

        this.drawEventsOnCanvas(canvas)

        const resizeObserver = new ResizeObserver(resizeCanvas)
        resizeObserver.observe(timelineContainer)

        this.addCanvasTooltips(canvas)

        this._isRendering = false
        this.observeChanges()
    }

    private addCanvasTooltips(canvas: HTMLCanvasElement): void {
        const tooltip = document.createElement('div')
        tooltip.style.cssText = `
            position: fixed;
            display: none;
            white-space: pre-line;
            line-height: 1.4;
            background-color: var(--nve-sys-layer-overlay-background);
            color: var(--nve-sys-layer-overlay-color);
            border: 1px solid var(--nve-ref-border-color);
            border-radius: var(--nve-ref-border-radius-sm);
            padding: var(--nve-ref-space-xs) var(--nve-ref-space-sm);
            font-family: var(--nve-ref-type-font-family);
            font-size: var(--nve-ref-font-size-100);
            box-shadow: var(--nve-ref-shadow-300);
            z-index: 99999;
            max-width: 300px;
            pointer-events: none;
        `
        document.body.appendChild(tooltip)

        canvas.addEventListener('mousemove', (e) => {
            const rect = canvas.getBoundingClientRect()
            const x = e.clientX - rect.left
            const y = e.clientY - rect.top

            const eventIndex = this.findEventAtPosition(x, y, canvas)

            if (eventIndex !== -1) {
                canvas.style.cursor = 'pointer'
                const event = this._events[eventIndex]

                // Build tooltip content with badge for event type
                tooltip.innerHTML = ''

                // Event type badge
                const badge = document.createElement('nve-badge')
                badge.setAttribute('color', event.color)
                badge.textContent = event.eventType.replace(/_/g, ' ')
                tooltip.appendChild(badge)

                // Additional info lines
                const infoContainer = document.createElement('div')
                infoContainer.style.cssText = `
                    display: flex;
                    flex-direction: column;
                    gap: var(--nve-ref-space-xs);
                    margin-top: var(--nve-ref-space-xs);
                `

                if (event.tags.ticket) {
                    const ticketLine = document.createElement('div')
                    ticketLine.textContent = `Ticket: ${event.tags.ticket}`
                    infoContainer.appendChild(ticketLine)

                    const statusLine = document.createElement('div')
                    if (event.tags.status) {
                        statusLine.textContent = `Status: ${event.tags.status}`
                    } else {
                        const isOpen =
                            event.tags.resolved?.toLowerCase() !== 'true'
                        statusLine.textContent = `Status: ${isOpen ? 'OPEN' : 'CLOSED'}`
                    }
                    infoContainer.appendChild(statusLine)

                    if (event.tags.reason) {
                        const reasonLine = document.createElement('div')
                        reasonLine.textContent = `Reason: ${event.tags.reason}`
                        infoContainer.appendChild(reasonLine)
                    }
                }

                const timeLine = document.createElement('div')
                timeLine.textContent = `Time: ${event.timestamp.toLocaleString()}`
                infoContainer.appendChild(timeLine)

                tooltip.appendChild(infoContainer)
                tooltip.style.display = 'block'

                let left = e.clientX + 10
                let top = e.clientY - 10

                const tooltipWidth = 300
                if (left + tooltipWidth > window.innerWidth) {
                    left = e.clientX - tooltipWidth - 10
                }

                const tooltipRect = tooltip.getBoundingClientRect()
                if (top + tooltipRect.height > window.innerHeight) {
                    top = e.clientY - tooltipRect.height - 10
                }

                tooltip.style.left = `${left}px`
                tooltip.style.top = `${top}px`
            } else {
                canvas.style.cursor = 'default'
                tooltip.style.display = 'none'
            }
        })

        canvas.addEventListener('mouseleave', () => {
            canvas.style.cursor = 'default'
            tooltip.style.display = 'none'
        })
    }

    private findEventAtPosition(
        x: number,
        y: number,
        canvas: HTMLCanvasElement
    ): number {
        const scale = window.devicePixelRatio
        const canvasWidth = canvas.width / scale
        const canvasHeight = canvas.height / scale

        const eventCount = this._events.length
        const timelineStartPercent = 5
        const timelineEndPercent = 95
        const timelineWidth = timelineEndPercent - timelineStartPercent

        for (let i = 0; i < this._events.length; i++) {
            const event = this._events[i]
            const laneIndex = this._lanes.findIndex((l) => {
                return l.id === event.owner
            })
            const position =
                eventCount > 1
                    ? (i / (eventCount - 1)) * timelineWidth +
                      timelineStartPercent
                    : 50

            // Use same calculation as lane positioning
            const topBottomMargin = 4
            const totalLaneSpace = 100 - topBottomMargin * 2
            const laneHeightPercent = totalLaneSpace / this._lanes.length
            const laneHeight = laneHeightPercent * 0.85
            const gapSize = laneHeightPercent * 0.15
            const laneTopPercent =
                topBottomMargin + laneHeightPercent * laneIndex + gapSize / 2

            const eventX = (position / 100) * canvasWidth
            const laneTopPixels = (laneTopPercent / 100) * canvasHeight
            const laneHeightPixels = (laneHeight / 100) * canvasHeight
            const eventY = laneTopPixels + laneHeightPixels / 2

            const hitRadius = 10

            if (
                Math.abs(x - eventX) <= hitRadius &&
                Math.abs(y - eventY) <= hitRadius
            ) {
                return i
            }
        }

        return -1
    }

    private drawEventsOnCanvas(canvas: HTMLCanvasElement): void {
        const ctx = canvas.getContext('2d')
        if (!ctx) return

        ctx.clearRect(0, 0, canvas.width, canvas.height)

        const scale = window.devicePixelRatio
        ctx.save()
        ctx.scale(scale, scale)

        const eventCount = this._events.length
        const timelineStartPercent = 5
        const timelineEndPercent = 95
        const timelineWidth = timelineEndPercent - timelineStartPercent

        const canvasWidth = canvas.width / scale
        const canvasHeight = canvas.height / scale

        // Calculate all event positions first
        const eventPositions: { x: number; y: number; owner: string }[] = []

        this._events.forEach((event, index) => {
            const laneIndex = this._lanes.findIndex((l) => {
                return l.id === event.owner
            })
            const position =
                eventCount > 1
                    ? (index / (eventCount - 1)) * timelineWidth +
                      timelineStartPercent
                    : 50

            // Use same calculation as lane positioning
            const topBottomMargin = 4
            const totalLaneSpace = 100 - topBottomMargin * 2
            const laneHeightPercent = totalLaneSpace / this._lanes.length
            const laneHeight = laneHeightPercent * 0.85
            const gapSize = laneHeightPercent * 0.15
            const laneTopPercent =
                topBottomMargin + laneHeightPercent * laneIndex + gapSize / 2

            const x = (position / 100) * canvasWidth
            const laneTopPixels = (laneTopPercent / 100) * canvasHeight
            const laneHeightPixels = (laneHeight / 100) * canvasHeight
            const y = laneTopPixels + laneHeightPixels / 2

            eventPositions.push({ x, y, owner: event.owner })
        })

        // Phase 1: Draw all connecting lines first (background)
        for (let i = 0; i < eventPositions.length - 1; i++) {
            const current = eventPositions[i]
            const next = eventPositions[i + 1]

            const isOwnerChange = current.owner !== next.owner

            ctx.save()
            ctx.strokeStyle = isOwnerChange ? '#6b7280' : '#9ca3af'
            ctx.lineWidth = 1.5
            ctx.lineCap = 'round'

            ctx.beginPath()
            ctx.moveTo(current.x, current.y)
            ctx.lineTo(next.x, next.y)
            ctx.stroke()
            ctx.restore()
        }

        // Phase 2: Draw all events on top (foreground)
        const style = getComputedStyle(this)
        this._events.forEach((event, index) => {
            const position = eventPositions[index]
            if (!position) return

            const color =
                style.getPropertyValue(`--nve-ref-color-${event.color}-1000`) ||
                '#9ca3af'
            const borderColor = '#9ca3af'
            const shape = this.getEventShape(event)

            ctx.save()
            ctx.translate(position.x, position.y)

            ctx.fillStyle = color
            ctx.beginPath()

            switch (shape) {
                case 'circle':
                    ctx.arc(0, 0, 7, 0, 2 * Math.PI)
                    break
                case 'diamond':
                    ctx.moveTo(0, -7)
                    ctx.lineTo(7, 0)
                    ctx.lineTo(0, 7)
                    ctx.lineTo(-7, 0)
                    ctx.closePath()
                    break
                case 'square':
                    ctx.rect(-7, -7, 14, 14)
                    break
                default:
                    ctx.arc(0, 0, 7, 0, 2 * Math.PI)
            }

            ctx.fill()

            ctx.strokeStyle = borderColor
            ctx.lineWidth = 1.5
            ctx.stroke()

            ctx.restore()
        })

        ctx.restore()
    }
}

export default function () {
    // Register the custom element when this function is called
    customElements.define('expanded-timeline', ExpandedTimeline)
}
