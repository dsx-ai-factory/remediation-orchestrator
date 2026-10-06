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
 * Triggers use the standard `popovertarget="<id>"` to associate with the
 * shared dropdown, and `data-dropdown-content-id="<template-id>"` to reference
 * a <template> element containing the menu items to clone.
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
 * <nve-icon-button id="btn-1" popovertarget="my-actions" data-dropdown-content-id="actions-row-1"></nve-icon-button>
 * ```
 */

export type UseSharedDropdownOptions = {
    id: string
}

const sharedDropdowns = new Map<string, HTMLElement>()

export function useSharedDropdown({ id }: UseSharedDropdownOptions): void {
    if (sharedDropdowns.has(id)) return

    const dropdown = document.createElement('nve-dropdown')
    dropdown.id = id
    // Start hidden so the NVE popover controller doesn't auto-show at (0,0)
    // during connectedCallback. We remove hidden on first open attempt.
    dropdown.hidden = true
    const menu = document.createElement('nve-menu')
    dropdown.appendChild(menu)
    document.body.appendChild(dropdown)
    sharedDropdowns.set(id, dropdown)

    // Populate menu content from the trigger's template before the dropdown opens.
    // The nve-icon-button TypeNativePopoverTriggerController handles the click ->
    // togglePopover() call via popovertarget. We intercept beforetoggle to swap content.
    dropdown.addEventListener('beforetoggle', ((e: ToggleEvent) => {
        if (e.newState !== 'open') return
        // Un-hide on first real open so the popover can show
        dropdown.hidden = false

        const source = (e as ToggleEvent & { source?: HTMLElement }).source
        if (!source) return

        const contentId = source.getAttribute('data-dropdown-content-id')
        if (!contentId) return

        const template = document.getElementById(
            contentId
        ) as HTMLTemplateElement | null
        if (!template) return

        menu.replaceChildren(template.content.cloneNode(true))
        // Process cloned nodes for HTMX so hx-* attributes (e.g. hx-post,
        // hx-confirm on signal store actions) are initialized.
        ;(window as any).htmx.process(menu)
        dropdown.setAttribute('anchor', source.id)
    }) as EventListener)

    // Clear anchor on close so the next trigger's source isn't overridden
    // by the previous anchor (the trigger controller reads anchor to resolve source)
    dropdown.addEventListener('toggle', ((e: ToggleEvent) => {
        if (e.newState === 'closed') {
            dropdown.removeAttribute('anchor')
        }
    }) as EventListener)
}

/**
 * Refresh shared dropdowns after HTMX swaps by ensuring they're still in the DOM.
 */
export function refreshSharedDropdowns(): void {
    for (const [, dropdown] of sharedDropdowns) {
        if (!dropdown.isConnected) {
            document.body.appendChild(dropdown)
        }
    }
}
