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
 * Shared tooltip management for Maestro.
 * Provides functionality to create shared tooltips that work with dynamic content.
 *
 * Uses the native `interestfor` attribute for tooltip triggers (replacing the
 * old `popovertarget` approach). The browser handles hover, positioning, and
 * anchor association natively. We listen for the `toggle` event to update
 * tooltip content based on `e.source`.
 *
 * @see https://ai-infra.gitlab-master-pages.nvidia.com/elements/docs/elements/tooltip/#dynamic-trigger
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

    const tooltip = document.createElement('nve-tooltip')
    tooltip.id = id
    tooltip.dataset.testid = 'shared-tooltip'
    const offsetStyle = 'translate: 0 -11px;'
    if (style) {
        tooltip.setAttribute('style', `${offsetStyle} ${style}`)
    } else {
        tooltip.setAttribute('style', offsetStyle)
    }
    if (position) {
        tooltip.setAttribute('position', position)
    }
    if (alignment) {
        tooltip.setAttribute('alignment', alignment)
    }
    document.body.appendChild(tooltip)

    function updateTooltipContent(trigger: HTMLElement): boolean {
        // Only show tooltip if content is truncated
        if (
            showOnlyWhenTruncated &&
            trigger.scrollWidth <= trigger.clientWidth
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

    // Only nve-button/nve-icon-button have the TypeInterestController
    // polyfill that dispatches interest/loseinterest events. All other
    // elements (plain HTML and custom elements like nve-badge) need
    // event delegation to trigger the tooltip.
    const selector = `[interestfor="${id}"]`

    document.addEventListener(
        'pointerenter',
        (e: Event) => {
            const el = e.target as HTMLElement | null
            const trigger = el?.closest?.(selector) as HTMLElement | null
            if (!trigger) {
                return
            }
            if (
                showOnlyWhenTruncated &&
                trigger.scrollWidth <= trigger.clientWidth
            ) {
                return
            }
            updateTooltipContent(trigger)
            ;(tooltip.showPopover as (options?: any) => void)({
                source: trigger,
            })
        },
        true
    )

    document.addEventListener(
        'pointerleave',
        (e: Event) => {
            const el = e.target as HTMLElement | null
            const trigger = el?.closest?.(selector) as HTMLElement | null
            if (!trigger) {
                return
            }
            tooltip.hidePopover()
        },
        true
    )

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
