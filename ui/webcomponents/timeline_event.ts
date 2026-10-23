// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { ElementsTagColor } from './types'

// Keep these colors in sync with GetEventTypeBadgeColor in modules/history/ui.go.
const DEFAULT_EVENT_TYPE_COLORS: Readonly<Record<string, ElementsTagColor>> = {
    ENTERED_BREAKFIX: 'yellow-amber',
    DIAGNOSED: 'purple-violet',
    AUTOMATED_REMEDIATION: 'purple-lavender',
    VALIDATION: 'lime-pear',
    REPAIR: 'yellow-nova',
    ASSIGNED_TO_ENGINEER: 'pink-rose',
    ASSIGNED_TO_OPERATOR: 'blue-cobalt',
    ASSIGNED_TO_PROVIDER: 'teal-cyan',
    EXITED_BREAKFIX: 'green-grass',
    QUARANTINE: 'pink-magenta',
    SCREENTEST: 'gray-slate',
    SEEN: 'teal-seafoam',
    UNSEEN: 'orange-pumpkin',
    GPURTM_FAILURE_PREDICTED: 'red',
}

const DOT_RENDERER_CLASSES = [
    'duration-200',
    'group-focus-visible:h-4',
    'group-focus-visible:w-4',
    'group-hover:h-4',
    'group-hover:w-4',
    'h-3',
    'rounded-full',
    'transition-all',
    'w-3',
]

const TIMELINE_DOT_SIZE_PX = 12
const DEFAULT_MINIMUM_MARKER_SPACING_PX = TIMELINE_DOT_SIZE_PX * 0.7

// BigInt preserves database IDs beyond Number's safe integer range. Missing IDs
// use zero so timestamp ties keep their input order before numbered events.
export function compareTimelineEvents(
    a: { timestamp: Date; eventId: bigint },
    b: { timestamp: Date; eventId: bigint }
): number {
    const timeDifference = a.timestamp.getTime() - b.timestamp.getTime()
    if (timeDifference !== 0) return timeDifference

    return Number(a.eventId - b.eventId)
}

export function resolveTimelineEventColor(element: Element): ElementsTagColor {
    const explicitColor = element.getAttribute('color') as ElementsTagColor
    if (explicitColor) return explicitColor

    const eventType = element.getAttribute('event-type') || ''
    return DEFAULT_EVENT_TYPE_COLORS[eventType] || 'gray-slate'
}

export function timelineEventColorVariable(color: ElementsTagColor): string {
    return `var(--nve-ref-color-${color}-900)`
}

export function calculateTimelineMarkerPositions(
    rawPositions: number[],
    timelineWidth: number,
    // Keep at least 70% of the 12px dot width between centers so dots overlap by no more than 30%.
    idealMinimumSpacing = DEFAULT_MINIMUM_MARKER_SPACING_PX
): number[] {
    if (rawPositions.length <= 1 || timelineWidth <= 0) return rawPositions

    // Reduce the spacing when the timeline cannot fit every dot at the ideal spacing.
    const maximumSpacing = timelineWidth / (rawPositions.length - 1)
    const minimumSpacing = Math.min(idealMinimumSpacing, maximumSpacing)
    const adjustedPixels = rawPositions.map(function convertToPixels(position) {
        return (position / 100) * timelineWidth
    })

    // Adjust crowded positions until they meet the selected spacing or reach the safety limit.
    let iterations = 0
    while (iterations < 100) {
        let needsAdjustment = false

        for (let index = 0; index < adjustedPixels.length - 1; index += 1) {
            const spacing = adjustedPixels[index + 1] - adjustedPixels[index]
            if (spacing >= minimumSpacing) continue

            needsAdjustment = true
            const deficit = minimumSpacing - spacing
            const halfDeficit = deficit / 2
            let leftShift = halfDeficit
            let rightShift = halfDeficit

            // Spread each pair equally unless a timeline boundary limits one side.
            if (adjustedPixels[index] - leftShift < 0) {
                leftShift = adjustedPixels[index]
                rightShift = deficit - leftShift
            }
            if (adjustedPixels[index + 1] + rightShift > timelineWidth) {
                rightShift = timelineWidth - adjustedPixels[index + 1]
                leftShift = deficit - rightShift
            }

            adjustedPixels[index] = Math.max(
                0,
                adjustedPixels[index] - leftShift
            )
            adjustedPixels[index + 1] = Math.min(
                timelineWidth,
                adjustedPixels[index + 1] + rightShift
            )

            // Propagate the adjustment through earlier and later neighbors.
            for (let previous = index - 1; previous >= 0; previous -= 1) {
                if (
                    adjustedPixels[previous + 1] - adjustedPixels[previous] <
                    minimumSpacing
                ) {
                    adjustedPixels[previous] = Math.max(
                        0,
                        adjustedPixels[previous + 1] - minimumSpacing
                    )
                }
            }

            for (
                let next = index + 2;
                next < adjustedPixels.length;
                next += 1
            ) {
                if (
                    adjustedPixels[next] - adjustedPixels[next - 1] <
                    minimumSpacing
                ) {
                    adjustedPixels[next] = Math.min(
                        timelineWidth,
                        adjustedPixels[next - 1] + minimumSpacing
                    )
                }
            }
        }

        if (!needsAdjustment) break
        iterations += 1
    }

    return adjustedPixels.map(function convertToPercentage(position) {
        return (position / timelineWidth) * 100
    })
}

export type TimelineEventPopoverData = {
    timestamp: Date
    eventType: string | null
    color: ElementsTagColor
    popoverContent: string
}

export type TimelineEventPopover = HTMLDivElement & {
    _scrollHandler?: () => void
    _resizeHandler?: () => void
}

function formatTimelineEventType(eventType: string | null): string {
    if (!eventType) return ''

    return eventType
        .replace(/_/g, ' ')
        .toLowerCase()
        .replace(/\b\w/g, function capitalizeLetter(letter: string) {
            return letter.toUpperCase()
        })
}

function updateTimelineEventPopoverPosition(
    popover: TimelineEventPopover,
    anchor: HTMLElement
): void {
    const anchorRect = anchor.getBoundingClientRect()
    const popoverRect = popover.getBoundingClientRect()
    const arrow = popover.querySelector<HTMLElement>('.timeline-arrow')
    if (!arrow) return

    const anchorCenterX = Math.round(anchorRect.left + anchorRect.width / 2)
    const anchorCenterY = Math.round(anchorRect.top + anchorRect.height / 2)
    let top = Math.round(anchorCenterY - popoverRect.height - 18)
    let showBelow = false
    if (top < 10) {
        top = Math.round(anchorCenterY + 18)
        showBelow = true
    }

    let left = Math.round(anchorCenterX - popoverRect.width / 2)
    const padding = 10
    if (left < padding) {
        left = padding
    } else if (left + popoverRect.width > window.innerWidth - padding) {
        left = Math.round(window.innerWidth - popoverRect.width - padding)
    }

    popover.style.top = `${top}px`
    popover.style.left = `${left}px`
    arrow.style.left = `${Math.round(anchorCenterX - left - 5)}px`
    if (showBelow) {
        arrow.style.bottom = 'auto'
        arrow.style.top = '-5px'
        arrow.style.transform = 'rotate(225deg)'
    } else {
        arrow.style.top = 'auto'
        arrow.style.bottom = '-5px'
        arrow.style.transform = 'rotate(45deg)'
    }
}

export function removeTimelineEventPopover(
    popover: TimelineEventPopover | null
): void {
    if (!popover) return
    if (popover._scrollHandler) {
        window.removeEventListener('scroll', popover._scrollHandler, true)
    }
    if (popover._resizeHandler) {
        window.removeEventListener('resize', popover._resizeHandler)
    }
    popover.remove()
}

export function removeUnpinnedTimelineEventPopovers(): void {
    document
        .querySelectorAll<TimelineEventPopover>(
            '.timeline-popover:not([data-pinned="true"])'
        )
        .forEach(removeTimelineEventPopover)
}

export function displayTimelineEventPopover(
    event: TimelineEventPopoverData,
    anchor: HTMLElement,
    options: {
        pinned?: boolean
        onClose?: () => void
    } = {}
): TimelineEventPopover {
    const pinned = options.pinned === true
    if (!pinned) removeUnpinnedTimelineEventPopovers()

    const popover = document.createElement('div') as TimelineEventPopover
    popover.className =
        'timeline-popover fixed border rounded-md p-3 shadow-lg min-w-[200px] max-w-[300px] text-xs z-[9999]'
    popover.dataset.pinned = String(pinned)
    popover.dataset.testid = 'timeline-event-popover'
    popover.style.backgroundColor = 'var(--nve-sys-layer-overlay-background)'
    popover.style.borderColor = 'var(--nve-ref-border-color)'
    popover.style.color = 'var(--nve-sys-layer-overlay-color)'
    popover.classList.add(
        pinned ? 'pointer-events-auto' : 'pointer-events-none'
    )

    const content = document.createElement('div')
    const header = document.createElement('div')
    header.className = 'font-semibold mb-density-sm'
    header.style.color = `var(--nve-ref-color-${event.color}-1000)`
    header.textContent = formatTimelineEventType(event.eventType)
    content.appendChild(header)

    const timeContainer = document.createElement('div')
    timeContainer.className = 'mb-density-md'
    const timeRenderer = document.createElement('time-renderer')
    timeRenderer.dataset.testid = 'timeline-event-popover-time'
    timeRenderer.setAttribute('timestamp', event.timestamp.toISOString())
    timeRenderer.setAttribute('format', 'full')
    timeRenderer.className = 'text-[11px]'
    timeRenderer.style.color = 'var(--nve-sys-text-muted-color)'
    timeContainer.appendChild(timeRenderer)
    content.appendChild(timeContainer)

    if (event.popoverContent) {
        const customContent = document.createElement('div')
        customContent.className =
            'border-t mt-density-md pt-density-md text-[11px] overflow-hidden break-words'
        customContent.style.borderColor = 'var(--nve-ref-border-color)'
        customContent.innerHTML = event.popoverContent
        content.appendChild(customContent)
    }

    if (pinned) {
        const closeButton = document.createElement('button')
        closeButton.setAttribute('aria-label', 'Close event details')
        closeButton.innerHTML = '&times;'
        closeButton.className =
            'absolute top-1 right-1 w-5 h-5 text-base leading-none cursor-pointer flex items-center justify-center'
        closeButton.style.color = 'var(--nve-sys-text-muted-color)'
        closeButton.addEventListener('mouseenter', function emphasizeClose() {
            closeButton.style.color = 'var(--nve-sys-text-emphasis-color)'
        })
        closeButton.addEventListener('mouseleave', function muteClose() {
            closeButton.style.color = 'var(--nve-sys-text-muted-color)'
        })
        closeButton.addEventListener('click', function closePopover(event) {
            event.stopPropagation()
            options.onClose?.()
            removeTimelineEventPopover(popover)
        })
        popover.appendChild(closeButton)
    }

    popover.appendChild(content)
    const arrow = document.createElement('div')
    arrow.className =
        'timeline-arrow absolute w-[10px] h-[10px] border-r border-b pointer-events-none'
    arrow.style.backgroundColor = 'var(--nve-sys-layer-overlay-background)'
    arrow.style.borderColor = 'var(--nve-ref-border-color)'
    popover.appendChild(arrow)

    document.body.appendChild(popover)
    updateTimelineEventPopoverPosition(popover, anchor)
    const updatePosition = function updatePosition(): void {
        if (document.body.contains(popover)) {
            updateTimelineEventPopoverPosition(popover, anchor)
        }
    }
    popover._scrollHandler = updatePosition
    popover._resizeHandler = updatePosition
    window.addEventListener('scroll', updatePosition, true)
    window.addEventListener('resize', updatePosition)
    return popover
}

class TimelineEvent extends HTMLElement {
    private _hoverPopover: TimelineEventPopover | null = null

    static get observedAttributes(): string[] {
        return [
            'timestamp',
            'event-type',
            'status',
            'color',
            'renderer',
            'popover-trigger',
        ]
    }

    connectedCallback(): void {
        this.render()
        this.addEventListener('mouseenter', this.showHoverPopover)
        this.addEventListener('mouseleave', this.hideHoverPopover)
    }

    disconnectedCallback(): void {
        this.removeEventListener('mouseenter', this.showHoverPopover)
        this.removeEventListener('mouseleave', this.hideHoverPopover)
        this.hideHoverPopover()
    }

    attributeChangedCallback(): void {
        this.render()
    }

    private render(): void {
        this.classList.remove(...DOT_RENDERER_CLASSES, 'h-4', 'w-4')
        this.style.removeProperty('background-color')
        this.style.removeProperty('border')
        this.style.removeProperty('box-shadow')
        delete this.dataset.color

        if (this.getAttribute('renderer') !== 'dot') return

        const color = resolveTimelineEventColor(this)
        this.dataset.color = color
        this.setAttribute('aria-hidden', 'true')
        this.classList.add(...DOT_RENDERER_CLASSES)
        this.style.backgroundColor = timelineEventColorVariable(color)
        this.style.border = '1.5px solid var(--nve-ref-border-color-muted)'
        this.style.boxShadow = 'var(--nve-ref-shadow-200)'
    }

    private showHoverPopover = (): void => {
        if (
            this.getAttribute('renderer') !== 'dot' ||
            this.getAttribute('popover-trigger') !== 'hover'
        ) {
            return
        }
        const timestamp = new Date(this.getAttribute('timestamp') || '')
        if (Number.isNaN(timestamp.getTime())) return

        this._hoverPopover = displayTimelineEventPopover(
            {
                timestamp,
                eventType: this.getAttribute('event-type'),
                color: resolveTimelineEventColor(this),
                popoverContent: this.innerHTML.trim(),
            },
            this
        )
    }

    private hideHoverPopover = (): void => {
        removeTimelineEventPopover(this._hoverPopover)
        this._hoverPopover = null
    }
}

export function registerTimelineEvent(): void {
    if (!customElements.get('timeline-event')) {
        customElements.define('timeline-event', TimelineEvent)
    }
}
