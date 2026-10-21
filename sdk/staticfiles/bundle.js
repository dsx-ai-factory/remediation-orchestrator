// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import './htmx-setup'
import { Chart } from 'chart.js/auto'

window.Chart = Chart

// Preserve scroll positions across morph swaps (agent-detail 5s refresh).
//
// htmx-setup.ts's afterSettle only saves descendants of the morph target.
// The actual scroll container may be inside nve-page's shadow DOM (outside
// the target), so we save ALL scroll positions before any DOM changes fire,
// piercing every shadow root, then restore after afterSettle completes.
//
// bundle.js event listeners run after htmx-setup.ts (import order), so our
// afterSettle handler fires after the remove/reinsert there.

function collectScrollPositions() {
    const entries = []
    function traverse(root) {
        for (const el of root.querySelectorAll('*')) {
            if (el.scrollTop !== 0 || el.scrollLeft !== 0) {
                entries.push({ el, top: el.scrollTop, left: el.scrollLeft })
            }
            if (el.shadowRoot) traverse(el.shadowRoot)
        }
    }
    traverse(document)
    return { entries, windowY: window.scrollY }
}

let savedScroll = null

document.addEventListener('htmx:beforeSwap', function (ev) {
    if (ev.detail?.target?.id !== 'agent-detail-container') return
    savedScroll = collectScrollPositions()
})

document.addEventListener('htmx:afterSettle', function (ev) {
    if (ev.detail?.target?.id !== 'agent-detail-container' || !savedScroll)
        return
    const s = savedScroll
    savedScroll = null
    window.scrollTo(0, s.windowY)
    for (const { el, top, left } of s.entries) {
        el.scrollTop = top
        el.scrollLeft = left
    }
})
