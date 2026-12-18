// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

export function setupTopNavOverflow(topNav: HTMLElement): () => void {
    const links = topNav.querySelector<HTMLElement>('#top-nav-links')!
    const more = topNav.querySelector<HTMLElement>('#top-nav-more')!
    const dropdown = topNav.querySelector<HTMLElement>(
        '#top-nav-more-dropdown'
    )!
    const entries = Array.from(
        topNav.querySelectorAll<HTMLElement>('[data-top-nav-entry]')
    )
    const overflowEntries = Array.from(
        topNav.querySelectorAll<HTMLElement>('[data-top-nav-more-entry]')
    )
    let visibleCount = entries.length
    let frame: number | null = null

    function fitItems(): void {
        frame = null
        if (topNav.hidden) return
        // Measure the real controls after fonts, tenant labels, or viewport sizes
        // change. Popovers stay mounted so their anchor state survives resizing.
        for (const entry of entries) entry.hidden = false
        more.hidden = false
        // Reserve the overflow control itself. The surrounding header can wrap
        // when its controls cannot share a row, keeping every module reachable.
        const moreWidth = more.getBoundingClientRect().width
        links.style.setProperty('--top-nav-min-width', `${moreWidth}px`)
        const gap = parseFloat(getComputedStyle(links).columnGap) || 0
        const widths = entries.map(function measureEntry(entry) {
            return entry.getBoundingClientRect().width
        })
        const total =
            widths.reduce(function sumWidth(sum, width) {
                return sum + width
            }, 0) +
            Math.max(0, entries.length - 1) * gap
        let count = entries.length
        if (total > links.clientWidth) {
            let used = moreWidth
            count = 0
            for (const width of widths) {
                if (used + gap + width > links.clientWidth) break
                used += gap + width
                count++
            }
        }
        if (count !== visibleCount) {
            const active = document.activeElement
            const losingFocus =
                dropdown.contains(active) ||
                more === active ||
                entries.some(function hidesFocusedEntry(entry, index) {
                    return index >= count && entry.contains(active)
                })
            for (const popover of topNav.querySelectorAll<HTMLElement>(
                '[data-top-nav-entry] :popover-open, #top-nav-more-dropdown:popover-open'
            )) {
                popover.hidePopover()
            }
            if (losingFocus) {
                if (count < entries.length) more.focus()
                else
                    entries[visibleCount]
                        ?.querySelector<HTMLElement>(
                            'nve-button, a[href], button'
                        )
                        ?.focus()
            }
        }
        entries.forEach(function setEntryVisibility(entry, index) {
            entry.hidden = index >= count
            // Elements observes descendant hidden attributes as popover commands.
            // A display utility keeps overflow updates from opening the dropdown.
            overflowEntries[index].classList.toggle('hidden', index < count)
        })
        more.hidden = count === entries.length
        visibleCount = count
    }

    function scheduleFit(): void {
        if (frame === null) frame = requestAnimationFrame(fitItems)
    }

    const observer = new ResizeObserver(scheduleFit)
    observer.observe(links)
    for (const entry of entries) observer.observe(entry)
    document.addEventListener('maestro:ready', scheduleFit, { once: true })
    void document.fonts.ready.then(scheduleFit)
    document.fonts.addEventListener('loadingdone', scheduleFit)
    scheduleFit()
    return scheduleFit
}
