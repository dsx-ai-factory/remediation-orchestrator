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
 * Shared dropdown management for Remediation Orchestrator.
 * Creates a single nve-dropdown element that is reused across many triggers,
 * avoiding the performance cost of hundreds of popover elements in the DOM.
 *
 * Triggers use `data-shared-dropdown-id="<id>"` to associate with the shared
 * dropdown, and `data-dropdown-content-id="<template-id>"` to reference a
 * <template> element containing the menu items to clone. A delegated click
 * handler avoids installing an NVIDIA Elements ID-reference controller on
 * every trigger.
 *
 * @example
 * ```html
 * <script>
 *   window.maestro.useSharedDropdown({ id: 'my-actions' })
 * </script>
 *
 * <template id="actions-row-1">
 *   <nve-menu-item onclick="doThing('row1')">Action</nve-menu-item>
 * </template>
 * <nve-icon-button data-shared-dropdown-id="my-actions" data-dropdown-content-id="actions-row-1"></nve-icon-button>
 * ```
 */

export type UseSharedDropdownOptions = {
    id: string
}

type SharedDropdownElement = HTMLElement & {
    anchor: string | HTMLElement
    showPopover(): void
}

type SharedDropdown = {
    dropdown: SharedDropdownElement
    menu: HTMLElement
}

const sharedDropdowns = new Map<string, SharedDropdown>()
let delegatedClickHandlerInstalled = false

function getSharedDropdownTrigger(event: MouseEvent): HTMLElement | undefined {
    return event.composedPath().find((target): target is HTMLElement => {
        return (
            target instanceof HTMLElement &&
            target.hasAttribute('data-shared-dropdown-id')
        )
    })
}

function toggleSharedDropdown(trigger: HTMLElement): void {
    const dropdownId = trigger.getAttribute('data-shared-dropdown-id')
    if (!dropdownId) {
        throw new Error('Shared dropdown trigger is missing its dropdown ID')
    }

    const sharedDropdown = sharedDropdowns.get(dropdownId)
    if (!sharedDropdown) {
        throw new Error(`Shared dropdown not found: ${dropdownId}`)
    }

    const { dropdown, menu } = sharedDropdown
    if (dropdown.anchor === trigger && dropdown.matches(':popover-open')) {
        dropdown.hidePopover()
        return
    }

    const contentId = trigger.getAttribute('data-dropdown-content-id')
    if (!contentId) {
        throw new Error('Shared dropdown trigger is missing its content ID')
    }

    const template = document.getElementById(contentId)
    if (!(template instanceof HTMLTemplateElement)) {
        throw new Error(`Shared dropdown template not found: ${contentId}`)
    }

    menu.replaceChildren(template.content.cloneNode(true))
    // Process cloned nodes for HTMX so hx-* attributes (e.g. hx-post,
    // hx-confirm on signal store actions) are initialized.
    ;(window as any).htmx.process(menu)

    // Passing the element itself avoids Elements resolving an ID reference by
    // recursively walking the page's composed DOM for every row trigger.
    dropdown.anchor = trigger
    dropdown.hidden = false
    // NVIDIA Elements wraps showPopover() to pass the anchor as the native
    // popover source. Calling togglePopover() directly loses that association
    // and positions the dropdown at the viewport origin.
    dropdown.showPopover()
}

function installDelegatedClickHandler(): void {
    if (delegatedClickHandlerInstalled) return

    document.addEventListener(
        'click',
        function handleSharedDropdownClick(event) {
            if (!(event instanceof MouseEvent)) return
            const trigger = getSharedDropdownTrigger(event)
            if (trigger) toggleSharedDropdown(trigger)
        }
    )
    delegatedClickHandlerInstalled = true
}

export function useSharedDropdown({ id }: UseSharedDropdownOptions): void {
    if (sharedDropdowns.has(id)) return

    installDelegatedClickHandler()

    const dropdown = document.createElement(
        'nve-dropdown'
    ) as SharedDropdownElement
    dropdown.id = id
    dropdown.dataset.testid = `shared-dropdown-${id}`
    // Start hidden so the NVE popover controller doesn't auto-show at (0,0)
    // during connectedCallback. We remove hidden on first open attempt.
    dropdown.hidden = true
    const menu = document.createElement('nve-menu')
    dropdown.appendChild(menu)
    // Native dismissal must release the old row just like trigger toggling.
    // beforetoggle runs synchronously, so a queued close cannot clear a new anchor.
    dropdown.addEventListener(
        'beforetoggle',
        function releaseClosedAnchor(event) {
            if (
                event.target === dropdown &&
                (event as ToggleEvent).newState === 'closed'
            ) {
                dropdown.anchor = ''
            }
        }
    )
    document.body.appendChild(dropdown)
    sharedDropdowns.set(id, { dropdown, menu })
}

/**
 * Refresh shared dropdowns after HTMX swaps by ensuring they're still in the DOM.
 */
export function refreshSharedDropdowns(): void {
    for (const [, { dropdown }] of sharedDropdowns) {
        if (!dropdown.isConnected) {
            document.body.appendChild(dropdown)
        }
    }
}
