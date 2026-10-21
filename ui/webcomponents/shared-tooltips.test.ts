// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import { useSharedTooltip } from './shared-tooltips'

describe('useSharedTooltip', () => {
    beforeEach(() => {
        document.body.innerHTML = ''
    })

    afterEach(() => {
        jest.restoreAllMocks()
    })

    test('keeps a delegated tooltip open when moving between trigger descendants', () => {
        document.body.innerHTML = `
            <div data-shared-tooltip-id="test-tooltip" data-tooltip-content="Details">
                <span>Hover me</span><button>Action</button><a href="/details">Details</a>
            </div>
        `
        useSharedTooltip({ id: 'test-tooltip' })
        const trigger = document.querySelector<HTMLElement>(
            '[data-shared-tooltip-id="test-tooltip"]'
        )!
        const tooltip = document.getElementById(
            'test-tooltip'
        )! as HTMLElement & {
            anchor: string | HTMLElement
        }
        expect(tooltip.hidden).toBe(true)
        let open = false
        tooltip.showPopover = jest.fn(() => {
            open = true
        })
        tooltip.hidePopover = jest.fn(() => {
            const close = new Event('beforetoggle')
            Object.defineProperty(close, 'newState', { value: 'closed' })
            tooltip.dispatchEvent(close)
            open = false
        })
        jest.spyOn(tooltip, 'matches').mockImplementation(() => {
            return open
        })
        const text = trigger.querySelector('span')!
        const copy = trigger.querySelector('button')!
        const link = trigger.querySelector('a')!

        text.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
        text.dispatchEvent(
            new MouseEvent('pointerout', { bubbles: true, relatedTarget: copy })
        )
        copy.dispatchEvent(
            new MouseEvent('pointerover', {
                bubbles: true,
                relatedTarget: text,
            })
        )

        copy.dispatchEvent(
            new MouseEvent('pointerout', { bubbles: true, relatedTarget: link })
        )
        link.dispatchEvent(
            new MouseEvent('pointerover', {
                bubbles: true,
                relatedTarget: copy,
            })
        )
        link.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))

        expect(trigger.hasAttribute('interestfor')).toBe(false)
        expect(tooltip.anchor).toBe(trigger)
        expect(tooltip.hidden).toBe(false)
        expect(tooltip.textContent).toBe('Details')
        expect(tooltip.showPopover).toHaveBeenCalledTimes(1)
        expect(tooltip.hidePopover).not.toHaveBeenCalled()

        link.dispatchEvent(
            new MouseEvent('pointerout', {
                bubbles: true,
                relatedTarget: document.body,
            })
        )
        expect(tooltip.hidePopover).not.toHaveBeenCalled()
        link.dispatchEvent(
            new FocusEvent('focusout', {
                bubbles: true,
                relatedTarget: document.body,
            })
        )
        expect(tooltip.hidePopover).toHaveBeenCalledTimes(1)
    })

    test.each([
        ['delegated', 'data-shared-tooltip-id'],
        ['interest', 'interestfor'],
    ])(
        'uses the nearest %s trigger when an event bubbles',
        (name, attribute) => {
            const id = `nearest-trigger-${name}`
            const nestedID = `nested-tooltip-${name}`
            document.body.innerHTML = `
            <div data-shared-tooltip-id="${id}" data-tooltip-content="Full value">
                <span>Value</span><button ${attribute}="${nestedID}"><span>Action</span></button>
            </div>
        `
            useSharedTooltip({ id })
            useSharedTooltip({ id: nestedID })
            const outerTooltip = document.getElementById(id)!
            outerTooltip.showPopover = jest.fn()
            const innerTooltip = document.getElementById(nestedID)!
            innerTooltip.showPopover = jest.fn()
            jest.spyOn(innerTooltip, 'matches').mockReturnValue(false)
            const control = document.querySelector('button')!
            control.setAttribute('data-tooltip-content', 'Action details')
            const icon = control.querySelector('span')!

            icon.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))

            expect(outerTooltip.showPopover).not.toHaveBeenCalled()
            expect(innerTooltip.showPopover).toHaveBeenCalledTimes(1)
            expect(innerTooltip.textContent).toBe('Action details')
        }
    )

    test('measures marked text instead of the larger hover target', () => {
        document.body.innerHTML = `
            <div data-shared-tooltip-id="overflow-tooltip" data-tooltip-content="Full value">
                <span data-tooltip-overflow>Full value</span>
            </div>
        `
        useSharedTooltip({
            id: 'overflow-tooltip',
            showOnlyWhenTruncated: true,
        })
        const trigger = document.querySelector<HTMLElement>(
            '[data-shared-tooltip-id="overflow-tooltip"]'
        )!
        const text = trigger.querySelector('span')!
        const tooltip = document.getElementById('overflow-tooltip')!
        tooltip.showPopover = jest.fn()
        jest.spyOn(tooltip, 'matches').mockReturnValue(false)
        Object.defineProperty(text, 'clientWidth', { value: 100 })
        Object.defineProperty(text, 'scrollWidth', {
            value: 200,
            configurable: true,
        })

        trigger.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
        expect(tooltip.showPopover).toHaveBeenCalledTimes(1)

        Object.defineProperty(text, 'scrollWidth', { value: 100 })
        trigger.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
        expect(tooltip.showPopover).toHaveBeenCalledTimes(1)
    })

    test.each(['focus', 'pointer'])(
        'keeps the tooltip open when %s leaves but the other interaction remains',
        (leaving) => {
            const id = `overlap-${leaving}`
            document.body.innerHTML = `<div data-shared-tooltip-id="${id}" data-tooltip-content="Details"><a href="#">Details</a></div>`
            useSharedTooltip({ id })
            const trigger = document.querySelector('a')!
            const tooltip = document.getElementById(id)!
            let open = false
            tooltip.showPopover = jest.fn(() => {
                open = true
            })
            tooltip.hidePopover = jest.fn(() => {
                open = false
            })
            jest.spyOn(tooltip, 'matches').mockImplementation(() => {
                return open
            })

            trigger.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
            trigger.dispatchEvent(
                new MouseEvent('pointerover', { bubbles: true })
            )
            const focusOut = new FocusEvent('focusout', {
                bubbles: true,
                relatedTarget: document.body,
            })
            const pointerOut = new MouseEvent('pointerout', {
                bubbles: true,
                relatedTarget: document.body,
            })
            trigger.dispatchEvent(leaving === 'focus' ? focusOut : pointerOut)
            expect(tooltip.hidePopover).not.toHaveBeenCalled()
            trigger.dispatchEvent(leaving === 'focus' ? pointerOut : focusOut)
            expect(tooltip.hidePopover).toHaveBeenCalledTimes(1)
        }
    )

    test('releases closed anchors and interaction state before reopening on a new fragment', () => {
        const id = 'cleanup-tooltip'
        const fragment = document.createElement('section')
        fragment.innerHTML = `<a href="#" data-shared-tooltip-id="${id}" data-tooltip-content="Details">Details</a>`
        document.body.appendChild(fragment)
        useSharedTooltip({ id })
        const trigger = fragment.querySelector('a')!
        const tooltip = document.getElementById(id)! as HTMLElement & {
            anchor: string | HTMLElement
        }
        let open = false
        tooltip.showPopover = jest.fn(() => {
            open = true
        })
        tooltip.hidePopover = jest.fn(() => {
            open = false
        })
        jest.spyOn(tooltip, 'matches').mockImplementation(() => {
            return open
        })
        trigger.dispatchEvent(new FocusEvent('focusin', { bubbles: true }))
        trigger.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))
        expect(tooltip.anchor).toBe(trigger)

        const close = new Event('beforetoggle')
        Object.defineProperty(close, 'newState', { value: 'closed' })
        tooltip.dispatchEvent(close)
        open = false
        fragment.remove()
        expect(tooltip.anchor).toBe('')

        const replacement = fragment.cloneNode(true) as HTMLElement
        document.body.appendChild(replacement)
        const nextTrigger = replacement.querySelector('a')!
        nextTrigger.dispatchEvent(
            new MouseEvent('pointerover', { bubbles: true })
        )
        expect(tooltip.anchor).toBe(nextTrigger)
        expect(tooltip.showPopover).toHaveBeenCalledTimes(2)
        // A delayed toggle from the previous close must not clear the new anchor.
        const toggle = new Event('toggle')
        Object.defineProperty(toggle, 'newState', { value: 'closed' })
        tooltip.dispatchEvent(toggle)
        expect(tooltip.anchor).toBe(nextTrigger)
        nextTrigger.dispatchEvent(
            new MouseEvent('pointerout', {
                bubbles: true,
                relatedTarget: document.body,
            })
        )
        expect(tooltip.hidePopover).toHaveBeenCalledTimes(1)
    })
})
