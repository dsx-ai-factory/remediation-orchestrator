// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { describe, expect, jest, test } from '@jest/globals'
import {
    announceContentLoaded,
    CONTENT_LOADED_EVENT,
    decodeFragment,
    followFragment,
    type FragmentTargetEnv,
    type ScrollTarget,
} from './fragment_target.js'

type RecordingTarget = ScrollTarget & {
    tag: string
    events: string[]
    scrollOptions: unknown[]
    focusOptions: unknown[]
    attributes: Map<string, string>
    hidden: boolean
    hasFocus: boolean
}

type TargetSpec = {
    tag?: string
    attributes?: Record<string, string>
    hidden?: boolean
}

function recordingTarget({
    tag = 'div',
    attributes = {},
    hidden = false,
}: TargetSpec = {}): RecordingTarget {
    const target: RecordingTarget = {
        tag,
        hidden,
        hasFocus: false,
        events: [],
        scrollOptions: [],
        focusOptions: [],
        attributes: new Map(Object.entries(attributes)),
        scrollIntoView(options) {
            target.events.push('scroll')
            target.scrollOptions.push(options)
        },
        focus(options) {
            target.events.push('focus')
            target.focusOptions.push(options)
            target.hasFocus = !target.hidden
        },
        setAttribute(name, value) {
            target.attributes.set(name, value)
        },
        // Matches the production selector against this fake's tag and
        // attributes, so the tests use the real definition of focusable.
        matches(selector) {
            return selector.split(',').some((clause) => {
                const match = /^(\w*)(?:\[([\w-]+)\])?$/.exec(clause.trim())
                if (!match) throw new Error(`unsupported clause: ${clause}`)
                const [, clauseTag, attribute] = match
                return (
                    (clauseTag === '' || clauseTag === target.tag) &&
                    (attribute === undefined ||
                        target.attributes.has(attribute))
                )
            })
        },
    }
    return target
}

class FakeEnv implements FragmentTargetEnv<RecordingTarget> {
    fragmentValue = ''
    targets = new Map<string, RecordingTarget>()
    settledListeners = new Set<() => void>()
    inputListeners = new Set<() => void>()
    fragmentListeners = new Set<() => void>()
    layoutQueue: (() => void)[] = []

    fragment(): string {
        return this.fragmentValue
    }
    find(id: string): RecordingTarget | null {
        return this.targets.get(id) ?? null
    }
    isFocused(target: RecordingTarget): boolean {
        return target.hasFocus
    }
    afterLayout(callback: () => void): void {
        this.layoutQueue.push(callback)
    }
    onContentSettled(listener: () => void): () => void {
        return this.subscribe(this.settledListeners, listener)
    }
    onUserInput(listener: () => void): () => void {
        return this.subscribe(this.inputListeners, listener)
    }
    onFragmentChange(listener: () => void): () => void {
        return this.subscribe(this.fragmentListeners, listener)
    }
    subscribe(listeners: Set<() => void>, listener: () => void): () => void {
        listeners.add(listener)
        return function unsubscribe() {
            listeners.delete(listener)
        }
    }
    changeFragment(fragment: string): void {
        this.fragmentValue = fragment
        for (const listener of Array.from(this.fragmentListeners)) listener()
    }
    settle(): void {
        for (const listener of Array.from(this.settledListeners)) listener()
    }
    flushLayout(): void {
        const queue = this.layoutQueue
        this.layoutQueue = []
        for (const callback of queue) callback()
    }
    settleAndLayout(): void {
        this.settle()
        this.flushLayout()
    }
    userInput(): void {
        for (const listener of Array.from(this.inputListeners)) listener()
    }
    listenerCount(): number {
        return (
            this.settledListeners.size +
            this.inputListeners.size +
            this.fragmentListeners.size
        )
    }
}

function fakeEnv(
    fragment: string,
    targets: Record<string, RecordingTarget> = {}
): FakeEnv {
    const env = new FakeEnv()
    env.fragmentValue = fragment
    env.targets = new Map(Object.entries(targets))
    return env
}

function envWithTarget(target: RecordingTarget): FakeEnv {
    return fakeEnv('#row-1', { 'row-1': target })
}

describe('decodeFragment', () => {
    test('strips a leading # and percent-decodes the rest', () => {
        expect(decodeFragment('#report-MNST-host%2Db01')).toBe(
            'report-MNST-host-b01'
        )
    })
    test('decodes a value without a leading # as is', () => {
        expect(decodeFragment('row%2D1')).toBe('row-1')
    })
    test('returns null for an empty fragment', () => {
        expect(decodeFragment('')).toBeNull()
        expect(decodeFragment('#')).toBeNull()
    })
    test('logs and returns null for a malformed escape', () => {
        const consoleError = jest
            .spyOn(console, 'error')
            .mockImplementation(() => {
                // Silence the expected log.
            })
        try {
            expect(decodeFragment('#%E0%A4%A')).toBeNull()
            expect(consoleError).toHaveBeenCalled()
        } finally {
            consoleError.mockRestore()
        }
    })
})

describe('announceContentLoaded', () => {
    function recordingRoot(isConnected: boolean): {
        root: EventTarget & { isConnected: boolean }
        received: Event[]
    } {
        const root = Object.assign(new EventTarget(), { isConnected })
        const received: Event[] = []
        root.addEventListener(CONTENT_LOADED_EVENT, (event) => {
            received.push(event)
        })
        return { root, received }
    }

    test('dispatches a bubbling, composed event on a connected root', () => {
        const { root, received } = recordingRoot(true)
        announceContentLoaded(root)
        expect(received).toHaveLength(1)
        expect(received[0].bubbles).toBe(true)
        expect(received[0].composed).toBe(true)
    })

    test('throws and dispatches nothing for a root outside the document', () => {
        const { root, received } = recordingRoot(false)
        expect(() => {
            announceContentLoaded(root)
        }).toThrow('not in the document')
        expect(received).toHaveLength(0)
    })
})

describe('followFragment', () => {
    test('scrolls to and focuses a present target after layout', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        expect(target.events).toEqual([])
        env.flushLayout()
        expect(target.events).toEqual(['scroll', 'focus'])
        expect(target.scrollOptions).toEqual([{ block: 'start' }])
        expect(target.focusOptions).toEqual([{ preventScroll: true }])
    })

    test.each<{ name: string; target: TargetSpec; tabindex: string }>([
        { name: 'a div', target: {}, tabindex: '-1' },
        {
            name: 'a div with a tabindex',
            target: { attributes: { tabindex: '0' } },
            tabindex: '0',
        },
        { name: 'a button', target: { tag: 'button' }, tabindex: 'none' },
        {
            name: 'a link',
            target: { tag: 'a', attributes: { href: '#x' } },
            tabindex: 'none',
        },
        {
            name: 'an anchor without href',
            target: { tag: 'a' },
            tabindex: '-1',
        },
    ])('focuses $name (tabindex: $tabindex)', ({ target: spec, tabindex }) => {
        const target = recordingTarget(spec)
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        expect(target.focusOptions).toEqual([{ preventScroll: true }])
        expect(target.attributes.get('tabindex') ?? 'none').toBe(tabindex)
    })

    test('scrolls to a target that arrives with later content', () => {
        const target = recordingTarget()
        const env = fakeEnv('#row-1')
        followFragment(env)
        env.flushLayout()
        env.targets.set('row-1', target)
        env.settleAndLayout()
        expect(target.events).toEqual(['scroll', 'focus'])
    })

    test('scrolls to the target again as content settles, focusing it once', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        env.settleAndLayout()
        expect(target.events).toEqual(['scroll', 'focus', 'scroll'])
    })

    test('focuses the replacement when a swap replaces the target', () => {
        const first = recordingTarget()
        const swapped = recordingTarget()
        const env = envWithTarget(first)
        followFragment(env)
        env.flushLayout()
        env.targets.set('row-1', swapped)
        env.settleAndLayout()
        expect(first.events).toEqual(['scroll', 'focus'])
        expect(swapped.events).toEqual(['scroll', 'focus'])
    })

    test('focuses a hidden target once it is shown', () => {
        const target = recordingTarget({ hidden: true })
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        target.hidden = false
        env.settleAndLayout()
        env.settleAndLayout()
        expect(target.events).toEqual([
            'scroll',
            'focus',
            'scroll',
            'focus',
            'scroll',
        ])
    })

    test('stops following at reader input', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        env.userInput()
        env.settleAndLayout()
        expect(target.events).toEqual(['scroll', 'focus'])
        expect(env.settledListeners.size + env.inputListeners.size).toBe(0)
    })

    test('does not scroll when input arrives before the first layout', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        env.userInput()
        env.flushLayout()
        expect(target.events).toEqual([])
    })

    test('returns a function that stops following and watching', () => {
        const target = recordingTarget()
        const env = fakeEnv('#row-1')
        const stop = followFragment(env)
        stop()
        env.targets.set('row-1', target)
        env.settleAndLayout()
        env.changeFragment('#row%2D1')
        env.flushLayout()
        expect(target.events).toEqual([])
        expect(env.listenerCount()).toBe(0)
    })

    test('removes every listener when stopped after reader input', () => {
        const env = envWithTarget(recordingTarget())
        const stop = followFragment(env)
        env.userInput()
        stop()
        expect(env.listenerCount()).toBe(0)
    })

    test('watches only for fragment changes when there is no fragment', () => {
        const env = fakeEnv('')
        followFragment(env)
        expect(env.layoutQueue).toHaveLength(0)
        expect(env.listenerCount()).toBe(1)
    })

    test('stops following when the fragment changes to empty', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        env.changeFragment('')
        env.settleAndLayout()
        expect(target.events).toEqual(['scroll', 'focus'])
        expect(env.listenerCount()).toBe(1)
    })

    test('follows a fragment that appears later', () => {
        const target = recordingTarget()
        const env = fakeEnv('', { 'row-1': target })
        followFragment(env)
        env.changeFragment('#row-1')
        env.flushLayout()
        expect(target.events).toEqual(['scroll', 'focus'])
    })

    test('follows the new target after a fragment change', () => {
        const first = recordingTarget()
        const second = recordingTarget()
        const env = envWithTarget(first)
        env.targets.set('row-2', second)
        followFragment(env)
        env.changeFragment('#row-2')
        env.flushLayout()
        env.settleAndLayout()
        expect(first.events).toEqual([])
        expect(second.events).toEqual(['scroll', 'focus', 'scroll'])
        expect(env.listenerCount()).toBe(3)
    })

    test('follows the new target when the fragment changes after reader input', () => {
        const first = recordingTarget()
        const second = recordingTarget()
        const env = envWithTarget(first)
        env.targets.set('row-2', second)
        followFragment(env)
        env.flushLayout()
        env.userInput()
        env.changeFragment('#row-2')
        env.flushLayout()
        expect(first.events).toEqual(['scroll', 'focus'])
        expect(second.events).toEqual(['scroll', 'focus'])
        expect(env.listenerCount()).toBe(3)
    })

    test('focuses the target again when the fragment changes to the same id', () => {
        const target = recordingTarget()
        const env = envWithTarget(target)
        followFragment(env)
        env.flushLayout()
        env.changeFragment('#row%2D1')
        env.flushLayout()
        expect(target.events).toEqual(['scroll', 'focus', 'scroll', 'focus'])
    })
})
