// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// fragment_target keeps the URL fragment's target in view while the page is
// still loading content, and focuses it. The browser is passed in through
// FragmentTargetEnv, so this logic runs in jest without a DOM.

export const CONTENT_LOADED_EVENT = 'maestro:content-loaded'

/**
 * The content-loaded listener is on the document, so root must be in it. The
 * event is composed, so it also reaches the document from inside a shadow
 * root.
 */
export function announceContentLoaded(
    root: Pick<Node, 'isConnected' | 'dispatchEvent'>
): void {
    if (!root.isConnected) {
        throw new Error(
            'fragment_target: content-loaded root is not in the document'
        )
    }
    root.dispatchEvent(
        new Event(CONTENT_LOADED_EVENT, { bubbles: true, composed: true })
    )
}

const FOCUSABLE_SELECTOR =
    'a[href], button, input, select, textarea, summary, [tabindex], [contenteditable]'

export type ScrollTarget = Pick<
    HTMLElement,
    'scrollIntoView' | 'focus' | 'setAttribute' | 'matches'
>

export type FragmentTargetEnv<T extends ScrollTarget> = {
    fragment(): string
    find(id: string): T | null
    isFocused(target: T): boolean
    afterLayout(callback: () => void): void
    onContentSettled(listener: () => void): () => void
    onUserInput(listener: () => void): () => void
    onFragmentChange(listener: () => void): () => void
}

export function decodeFragment(raw: string): string | null {
    const value = raw.startsWith('#') ? raw.slice(1) : raw
    if (value === '') return null
    try {
        return decodeURIComponent(value)
    } catch {
        console.error('fragment_target: cannot decode the URL fragment', raw)
        return null
    }
}

export function followFragment<T extends ScrollTarget>(
    env: FragmentTargetEnv<T>
): () => void {
    let stopTarget = followTarget(env)
    const stopWatching = env.onFragmentChange(() => {
        stopTarget()
        stopTarget = followTarget(env)
    })
    return function stopFollowing() {
        stopWatching()
        stopTarget()
    }
}

function followTarget<T extends ScrollTarget>(
    env: FragmentTargetEnv<T>
): () => void {
    const decoded = decodeFragment(env.fragment())
    if (decoded === null) {
        return function stopNothing() {
            // Nothing to stop.
        }
    }

    let following = true
    let focused: T | null = null
    const cleanups: (() => void)[] = []

    const stop = function stop(): void {
        if (!following) return
        following = false
        for (const cleanup of cleanups) cleanup()
    }

    const focusTarget = function focusTarget(target: T): void {
        // tabindex -1 lets focus() land on the target without adding it to the
        // tab order.
        if (!target.matches(FOCUSABLE_SELECTOR)) {
            target.setAttribute('tabindex', '-1')
        }
        // The scroll already placed the target. Focus must not move it.
        target.focus({ preventScroll: true })
        // A hidden target ignores focus(). The next content event tries again.
        if (env.isFocused(target)) focused = target
    }

    const scrollToTarget = function scrollToTarget(): void {
        env.afterLayout(() => {
            // Following may have stopped while this waited for layout.
            if (!following) return
            // The target may not be rendered yet. The next content event
            // looks for it again.
            const target = env.find(decoded)
            if (!target) return
            target.scrollIntoView({ block: 'start' })
            // A swap can replace the target with a new element that has the
            // same id, and that one needs focus too.
            if (target !== focused) focusTarget(target)
        })
    }

    // Stop at the reader's first input, so content that loads later does not
    // pull the view away from where they went.
    cleanups.push(env.onUserInput(stop))
    cleanups.push(env.onContentSettled(scrollToTarget))
    scrollToTarget()
    return stop
}
