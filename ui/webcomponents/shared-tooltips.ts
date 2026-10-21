// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Shared tooltip management for Remediation Orchestrator.
 * Provides functionality to create shared tooltips that work with dynamic content.
 *
 * Triggers can use `data-shared-tooltip-id` for delegated hover and focus
 * handling. This avoids NVIDIA Elements resolving an `interestfor` ID
 * reference separately for every trigger in large, dynamic tables.
 *
 */

export type UseSharedTooltipOptions = {
    id: string
    style?: string
    contentMaxWidth?: string
    showOnlyWhenTruncated?: boolean
    position?: 'center' | 'top' | 'bottom' | 'left' | 'right'
    alignment?: 'start' | 'end' | 'center'
}

// Track shared tooltips for refreshing after HTMX swaps
const sharedTooltipIds = new Set<string>()

// Copy hints can disappear with their shadow roots without emitting close.
// A weak reference avoids retaining those detached controls and table rows.
let lastOpenedTooltip: WeakRef<HTMLElement> | undefined

// Elements' composed event reaches us from shadow roots. Native hint popovers
// and manual hints need the same exclusivity when either one is shared.
document.addEventListener('open', function dismissCompetingTooltip(event) {
    const opened = event.composedPath()[0]
    if (
        !(opened instanceof HTMLElement) ||
        opened.localName !== 'nve-tooltip' ||
        !opened.matches(':popover-open')
    ) {
        return
    }
    const previous = lastOpenedTooltip?.deref()
    if (
        previous !== opened &&
        previous?.isConnected &&
        previous.matches(':popover-open') &&
        (sharedTooltipIds.has(previous.id) || sharedTooltipIds.has(opened.id))
    ) {
        previous.hidePopover()
    }
    lastOpenedTooltip = new WeakRef(opened)
})

type SharedTooltipElement = HTMLElement & {
    anchor: string | HTMLElement
}

export function useSharedTooltip({
    id,
    style,
    contentMaxWidth,
    showOnlyWhenTruncated,
    position,
    alignment,
}: UseSharedTooltipOptions): void {
    if (document.getElementById(id)) {
        return
    }

    // Track this tooltip for refreshing after HTMX swaps
    sharedTooltipIds.add(id)

    const tooltip = document.createElement(
        'nve-tooltip'
    ) as SharedTooltipElement
    tooltip.id = id
    tooltip.dataset.testid = 'shared-tooltip'
    // Delegated triggers have no interestfor reference for Elements to discover.
    // Start hidden to prevent its controller from automatically opening them.
    tooltip.hidden = true
    if (style) {
        tooltip.setAttribute('style', style)
    }
    if (position) {
        tooltip.setAttribute('position', position)
    }
    if (alignment) {
        tooltip.setAttribute('alignment', alignment)
    }
    document.body.appendChild(tooltip)

    function updateTooltipContent(trigger: HTMLElement): boolean {
        const overflowTarget =
            trigger.querySelector<HTMLElement>('[data-tooltip-overflow]') ??
            trigger
        // Only show tooltip if content is truncated
        if (
            showOnlyWhenTruncated &&
            overflowTarget.scrollWidth <= overflowTarget.clientWidth
        ) {
            return false
        }

        // Check for content ID reference first (hidden element)
        const contentId = trigger.getAttribute('data-tooltip-content-id')
        if (contentId) {
            const contentEl = document.getElementById(contentId)
            if (contentEl) {
                if (contentMaxWidth) {
                    const wrapper = document.createElement('div')
                    wrapper.style.maxWidth = contentMaxWidth
                    wrapper.style.overflowWrap = 'break-word'
                    wrapper.innerHTML = contentEl.innerHTML
                    tooltip.innerHTML = ''
                    tooltip.appendChild(wrapper)
                } else {
                    tooltip.innerHTML = contentEl.innerHTML
                }
                return true
            }
        }

        // Fall back to inline content
        const content = trigger.getAttribute('data-tooltip-content')
        if (content) {
            if (contentMaxWidth) {
                const wrapper = document.createElement('div')
                wrapper.style.maxWidth = contentMaxWidth
                wrapper.style.overflowWrap = 'break-word'
                wrapper.textContent = content
                tooltip.innerHTML = ''
                tooltip.appendChild(wrapper)
            } else {
                tooltip.textContent = content
            }
            return true
        }

        return false
    }

    // Keep interestfor support for existing callers while allowing large
    // tables to opt out of a controller on every custom-element trigger.
    const selector = `[interestfor="${id}"], [data-shared-tooltip-id="${id}"]`

    const triggerSelector = '[interestfor], [data-shared-tooltip-id]'

    function findTrigger(event: Event): HTMLElement | undefined {
        const trigger = event
            .composedPath()
            .find((target): target is HTMLElement => {
                return (
                    target instanceof HTMLElement &&
                    target.matches(triggerSelector)
                )
            })
        return trigger?.matches(selector) ? trigger : undefined
    }

    let activeTrigger: HTMLElement | undefined
    let hoveredTrigger: HTMLElement | undefined
    let focusedTrigger: HTMLElement | undefined

    // Closed overlays outlive table replacements. Release every reference to
    // their rows, including when Escape or another popover dismisses them.
    // Use the synchronous event so reopening cannot race a queued close.
    tooltip.addEventListener(
        'beforetoggle',
        function releaseClosedTrigger(event) {
            if (
                event.target === tooltip &&
                (event as ToggleEvent).newState === 'closed'
            ) {
                tooltip.anchor = ''
                activeTrigger = undefined
                hoveredTrigger = undefined
                focusedTrigger = undefined
            }
        }
    )

    function showTrigger(trigger: HTMLElement): boolean {
        if (trigger === activeTrigger && tooltip.matches(':popover-open'))
            return true
        if (!updateTooltipContent(trigger)) return false

        if (tooltip.matches(':popover-open')) {
            // Native popovers only accept a new positioning source when opened.
            // Preserve interest across this close; ordinary dismissal clears it.
            const hovered = hoveredTrigger
            const focused = focusedTrigger
            tooltip.hidePopover()
            hoveredTrigger = hovered
            focusedTrigger = focused
        }
        activeTrigger = trigger
        // A direct anchor avoids resolving every table trigger by ID.
        tooltip.anchor = trigger
        tooltip.hidden = false
        tooltip.showPopover()
        return true
    }

    function showTooltip(event: Event): void {
        const trigger = findTrigger(event)
        if (!trigger) return
        const interactionTrigger = showTrigger(trigger) ? trigger : undefined
        if (event.type === 'focusin') {
            focusedTrigger = interactionTrigger
        } else {
            hoveredTrigger = interactionTrigger
        }
    }

    function hideTooltip(event: Event): void {
        const trigger = findTrigger(event)
        if (!trigger) return
        const next = (event as MouseEvent | FocusEvent).relatedTarget
        if (
            next instanceof Element &&
            next.closest(triggerSelector) === trigger
        )
            return
        if (event.type === 'focusout') {
            if (focusedTrigger === trigger) focusedTrigger = undefined
        } else {
            if (hoveredTrigger === trigger) hoveredTrigger = undefined
        }

        // Leaving one interaction must not dismiss the other. Prefer the
        // current anchor when both interactions refer to different cells.
        const remainingTrigger = [
            activeTrigger,
            hoveredTrigger,
            focusedTrigger,
        ].find((candidate) => {
            return (
                candidate?.isConnected &&
                (candidate === hoveredTrigger || candidate === focusedTrigger)
            )
        })
        if (!remainingTrigger || !showTrigger(remainingTrigger)) {
            tooltip.hidePopover()
        }
    }

    document.addEventListener('pointerover', showTooltip)
    document.addEventListener('pointerout', hideTooltip)
    document.addEventListener('focusin', showTooltip, true)
    document.addEventListener('focusout', hideTooltip, true)

    // Update content when tooltip opens from custom element triggers
    // (handled by the controller, but we still need to set content).
    tooltip.addEventListener('toggle', ((e: ToggleEvent) => {
        if (e.newState === 'open') {
            const source = (e as ToggleEvent & { source?: HTMLElement }).source
            if (source) {
                const hasContent = updateTooltipContent(source)
                if (!hasContent) {
                    tooltip.hidePopover()
                }
            }
        }
    }) as EventListener)
}

/**
 * Refresh shared tooltips by forcing nve-tooltip to rescan for interestfor elements.
 * This is needed after HTMX swaps in new content that contains interestfor elements.
 */
export function refreshSharedTooltips(): void {
    for (const id of sharedTooltipIds) {
        const tooltip = document.getElementById(id) as any
        // nve-tooltip is a LitElement, so requestUpdate() triggers re-initialization
        tooltip?.requestUpdate()
    }
}
