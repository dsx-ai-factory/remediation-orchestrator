// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// fragment_target_page follows the URL fragment's target on the page that
// loads this file, using the browser for everything fragment_target.ts needs.
// Load it with
// <script type="module" src="{{staticBundle `fragment_target_page.ts`}}">.
// Pages that add content outside htmx must call announceContentLoaded,
// imported from this file, or the target is not found or kept in view when
// that content loads.
//
// Targets must be in the light DOM, because a target inside a shadow root
// will not be found.
//
// The target is scrolled to the top of the element that scrolls it, which
// can be an inner element rather than the page. A page with a sticky header
// must set scroll-padding-top on that element to the height the header
// covers, or the header hides the target.

import {
    CONTENT_LOADED_EVENT,
    followFragment,
    type FragmentTargetEnv,
} from './fragment_target'

export { announceContentLoaded } from './fragment_target'

// Inputs that mean the reader has taken over. Scroll is not one of them,
// because followFragment's own scrollIntoView fires scroll events too.
const USER_INPUT_EVENTS = [
    'wheel',
    'touchstart',
    'pointerdown',
    'keydown',
] as const

const browserEnv: FragmentTargetEnv<HTMLElement> = {
    fragment() {
        return window.location.hash
    },
    find(id) {
        return document.getElementById(id)
    },
    // activeElement, because :focus does not match while the window lacks
    // system focus, even after focus() has landed.
    isFocused(target) {
        return document.activeElement === target
    },
    // Scroll once the new content is laid out, not when its event fires. Two
    // animation frames let content that resizes after its first render settle
    // before the scroll.
    afterLayout(callback) {
        requestAnimationFrame(() => {
            requestAnimationFrame(callback)
        })
    },
    onContentSettled(listener) {
        window.addEventListener('load', listener)
        document.addEventListener('htmx:afterSettle', listener)
        document.addEventListener(CONTENT_LOADED_EVENT, listener)
        return function removeContentListeners() {
            window.removeEventListener('load', listener)
            document.removeEventListener('htmx:afterSettle', listener)
            document.removeEventListener(CONTENT_LOADED_EVENT, listener)
        }
    },
    onUserInput(listener) {
        for (const name of USER_INPUT_EVENTS) {
            window.addEventListener(name, listener, {
                capture: true,
                passive: true,
            })
        }
        return function removeInputListeners() {
            for (const name of USER_INPUT_EVENTS) {
                window.removeEventListener(name, listener, { capture: true })
            }
        }
    },
    onFragmentChange(listener) {
        window.addEventListener('hashchange', listener)
        return function removeFragmentListener() {
            window.removeEventListener('hashchange', listener)
        }
    },
}

followFragment(browserEnv)
