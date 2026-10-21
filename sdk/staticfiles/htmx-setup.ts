// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import htmx from 'htmx.org'
import { Idiomorph } from 'idiomorph/htmx'

window.htmx = htmx

// ---------------------------------------------------------------------------
// Idiomorph global morph callbacks
// ---------------------------------------------------------------------------
// These apply automatically to every hx-swap="morph:..." in the app.
//
// Four cases need handling beyond a plain morph:
//
//   1. Light-DOM custom elements: they render into their own light DOM, so
//      idiomorph would diff rendered output against the server template and
//      corrupt the component.
//
//   2. nve-dropdown with `anchor`: idiomorph updates attributes in place while
//      NVE's positioning controller still references the pre-morph element,
//      causing the dropdown to snap to (0,0).
//
//   3. nve-accordion with data-preserve-expanded: expansion is client state the
//      server never sees, so its fragment renders the accordion collapsed and a
//      morph would strip `expanded` from one the user opened. That attribute is
//      held; contents and every other attribute still morph.
//
//   4. Grid columns and cells: NVE owns their roving tabindex state. Keeping
//      the grid connected means NVE may not reinitialize it after a morph, so
//      removing tabindex leaves keyboard navigation without an active cell.
//
// Anchored overlays are also dismissed before each morph swap because their
// position is computed relative to DOM nodes that idiomorph may replace or
// reorder during the pass.
// ---------------------------------------------------------------------------

// Deferred replacements for light-DOM custom elements and anchored dropdowns —
// collected during a synchronous morph pass, flushed in a single microtask
// after the morph.
let pendingReplacements: [HTMLElement, Node][] = []
let flushScheduled = false

function scheduleFlush(): void {
    if (flushScheduled) return
    flushScheduled = true
    queueMicrotask(() => {
        const batch = pendingReplacements
        pendingReplacements = []
        flushScheduled = false
        for (const [oldEl, newEl] of batch) {
            const imported = document.importNode(newEl, true) as HTMLElement
            oldEl.replaceWith(imported)
            htmx.process(imported)
        }
    })
}

function closeAffectedPopovers(target: HTMLElement): void {
    document
        .querySelectorAll<HTMLElement>('[popover]:popover-open')
        .forEach((popover) => {
            const popoverId = popover.id
            const anchorId = popover.getAttribute('anchor')
            const anchor = anchorId ? document.getElementById(anchorId) : null
            const isInsideTarget =
                popover === target || target.contains(popover)
            const isAnchoredInsideTarget =
                anchor instanceof HTMLElement && target.contains(anchor)
            const isTriggeredInsideTarget =
                popoverId !== '' &&
                target.querySelector(
                    `[popovertarget="${CSS.escape(popoverId)}"]`
                ) !== null

            if (
                !isInsideTarget &&
                !isAnchoredInsideTarget &&
                !isTriggeredInsideTarget
            ) {
                return
            }

            popover.hidePopover()
        })
}

Idiomorph.defaults.callbacks.beforeAttributeUpdated =
    function preserveClientState(
        attributeName: string,
        oldNode: Element,
        mutationType: 'update' | 'remove'
    ): boolean {
        if (mutationType !== 'remove') return true

        if (
            attributeName === 'expanded' &&
            oldNode.matches('nve-accordion[data-preserve-expanded]')
        ) {
            return false
        }

        return !(
            attributeName === 'tabindex' &&
            oldNode.matches('nve-grid-column, nve-grid-cell')
        )
    }

Idiomorph.defaults.callbacks.beforeNodeMorphed = (
    oldNode: Node,
    newNode: Node
): boolean => {
    if (!(oldNode instanceof HTMLElement) || !(newNode instanceof HTMLElement))
        return true

    // Light-DOM custom elements render directly into their own light DOM.
    // Idiomorph would diff rendered output against the server template,
    // corrupting the component. nve-dropdown with `anchor` also skips morphing
    // — idiomorph updates its attributes in place while NVE's positioning
    // controller still holds a reference to the pre-morph element, causing the
    // dropdown to snap to (0,0). Defer a full element swap for both cases to
    // avoid confusing idiomorph's iteration.
    const tag = oldNode.tagName.toLowerCase()
    if (
        customElements.get(tag) &&
        (!oldNode.shadowRoot || oldNode.hasAttribute('anchor'))
    ) {
        pendingReplacements.push([oldNode, newNode])
        scheduleFlush()
        return false
    }

    return true
}

// Close any open popovers inside the morph target before idiomorph runs.
// Popovers use anchor positioning tied to the pre-morph DOM; if they remain
// open while idiomorph replaces their anchor element, the browser recomputes
// position against a disconnected node and snaps the popover to (0,0).
// Filter dropdowns are reopened after settle so typing doesn't dismiss them.
// Pressing Enter is an explicit submit — suppress the reopen so the dropdown closes.
let pendingReopenDropdownId: string | null = null
let suppressFilterReopen = false

document.addEventListener('keydown', (e: KeyboardEvent) => {
    if (e.key !== 'Enter') return
    const input = e.target as HTMLElement | null
    if (!input?.closest('[id^="filter-dropdown-"]')) return
    suppressFilterReopen = true
})

document.addEventListener('htmx:beforeSwap', (evt: Event) => {
    const target = (evt as CustomEvent).detail?.target as
        HTMLElement | undefined
    if (!target) return
    if (!target.closest('[hx-swap*="morph"]')) return
    const tableRoot = target.closest('.table-component') ?? target
    pendingReopenDropdownId = null
    tableRoot.querySelectorAll(':popover-open').forEach((el) => {
        const popover = el as HTMLElement
        if (
            !suppressFilterReopen &&
            popover.id.startsWith('filter-dropdown-') &&
            popover.querySelector('input[type="text"]')
        ) {
            pendingReopenDropdownId = popover.id
        }
        popover.hidePopover()
    })
    suppressFilterReopen = false
})

// After idiomorph settles, flush any deferred element replacements collected
// during the morph pass and process htmx on each new element. Also nulls out
// stale popoverTargetElement references on trigger buttons whose target popover
// was replaced — the browser retains the reference but the element is no longer
// connected, which silently prevents the popover from opening on the next click.
document.addEventListener('htmx:afterSettle', (evt: Event) => {
    const target = (evt as CustomEvent).detail?.target as
        HTMLElement | undefined
    if (!target?.parentNode) return

    if (!target.closest('[hx-swap*="morph"]')) return

    closeAffectedPopovers(target)

    const batch = pendingReplacements
    pendingReplacements = []
    flushScheduled = false
    for (const [oldEl, newEl] of batch) {
        const imported = document.importNode(newEl, true) as HTMLElement
        oldEl.replaceWith(imported)
        htmx.process(imported)
    }

    target.querySelectorAll('[popovertarget]').forEach((btn) => {
        const el = btn as any
        if (el.popoverTargetElement && !el.popoverTargetElement.isConnected) {
            el.popoverTargetElement = null
        }
    })

    if (pendingReopenDropdownId) {
        const dropdown = document.getElementById(pendingReopenDropdownId)
        pendingReopenDropdownId = null
        if (dropdown) {
            // Elements hides the dropdown's contents on close; reopening the
            // native popover alone does not restore those contents after a morph.
            dropdown.hidden = false
            dropdown.showPopover?.()
            setTimeout(() => {
                dropdown
                    .querySelector<HTMLElement>('input[type="text"]')
                    ?.focus()
            }, 0)
        }
    }
})
