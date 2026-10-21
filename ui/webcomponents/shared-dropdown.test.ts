// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { beforeEach, describe, expect, jest, test } from '@jest/globals'
import { useSharedDropdown } from './shared-dropdown'

describe('useSharedDropdown', () => {
    beforeEach(() => {
        document.body.innerHTML = ''
    })

    test('opens from a delegated trigger without an ID-reference attribute', () => {
        const process = jest.fn()
        ;(
            window as unknown as {
                htmx: { process: (element: HTMLElement) => void }
            }
        ).htmx = { process }

        document.body.innerHTML = `
            <button
                data-shared-dropdown-id="test-actions"
                data-dropdown-content-id="test-actions-content"
            >Actions</button>
            <template id="test-actions-content"><button>Inspect</button></template>
        `
        useSharedDropdown({ id: 'test-actions' })

        const trigger = document.querySelector<HTMLElement>(
            '[data-shared-dropdown-id="test-actions"]'
        )
        const dropdown = document.querySelector<
            HTMLElement & {
                anchor: string | HTMLElement
                showPopover: () => void
            }
        >('#test-actions')
        if (!trigger || !dropdown) {
            throw new Error('Shared dropdown test fixture was not rendered')
        }
        const showPopover = jest.fn<() => void>()
        dropdown.showPopover = showPopover

        trigger.click()

        expect(trigger.hasAttribute('popovertarget')).toBe(false)
        expect(dropdown.anchor).toBe(trigger)
        expect(dropdown.hidden).toBe(false)
        expect(dropdown.textContent).toContain('Inspect')
        expect(process).toHaveBeenCalledTimes(1)
        expect(showPopover).toHaveBeenCalledTimes(1)
    })

    test('releases the anchor on native close and reanchors when reopened or switched', () => {
        ;(
            window as unknown as {
                htmx: { process: (element: HTMLElement) => void }
            }
        ).htmx = { process: jest.fn() }
        const fragment = document.createElement('section')
        fragment.innerHTML = `
            <button data-shared-dropdown-id="cleanup-menu" data-dropdown-content-id="cleanup-content">First</button>
            <button data-shared-dropdown-id="cleanup-menu" data-dropdown-content-id="cleanup-content">Second</button>
            <template id="cleanup-content"><button>Inspect</button></template>
        `
        document.body.appendChild(fragment)
        useSharedDropdown({ id: 'cleanup-menu' })
        const dropdown = document.getElementById(
            'cleanup-menu'
        )! as HTMLElement & { anchor: string | HTMLElement }
        let open = false
        dropdown.showPopover = jest.fn(() => {
            open = true
        })
        dropdown.hidePopover = jest.fn(() => {
            const close = new Event('beforetoggle')
            Object.defineProperty(close, 'newState', { value: 'closed' })
            dropdown.dispatchEvent(close)
            open = false
        })
        jest.spyOn(dropdown, 'matches').mockImplementation(() => {
            return open
        })
        const [first, second] = fragment.querySelectorAll('button')
        first.click()
        expect(dropdown.anchor).toBe(first)
        second.click()
        expect(dropdown.anchor).toBe(second)
        dropdown.hidePopover()
        fragment.remove()
        expect(dropdown.anchor).toBe('')

        document.body.appendChild(fragment)
        first.click()
        expect(dropdown.anchor).toBe(first)
        const toggle = new Event('toggle')
        Object.defineProperty(toggle, 'newState', { value: 'closed' })
        dropdown.dispatchEvent(toggle)
        expect(dropdown.anchor).toBe(first)
        first.click()
        expect(dropdown.anchor).toBe('')
        expect(dropdown.hidePopover).toHaveBeenCalledTimes(2)
    })
})
