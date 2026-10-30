// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeAll,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import registerTimezoneControls from './tz_controls'
import { useSharedTooltip } from './shared-tooltips'

beforeAll(() => {
    registerTimezoneControls()
})

beforeEach(() => {
    localStorage.setItem('user-timezone', 'UTC')
    jest.useFakeTimers()
    jest.setSystemTime(new Date('2026-10-30T14:30:00Z'))
    Object.defineProperty(window, 'maestro', {
        configurable: true,
        value: { useSharedTooltip, refreshSharedTooltips: jest.fn() },
    })
})

afterEach(() => {
    document.body.replaceChildren()
    localStorage.clear()
    jest.useRealTimers()
    jest.restoreAllMocks()
})

function render(timestamp: string): HTMLElement {
    const element = document.createElement('time-renderer')
    element.setAttribute('timestamp', timestamp)
    document.body.appendChild(element)
    return element
}

describe('time-renderer', () => {
    test('keeps decoded timestamp markup inert in the component and shared tooltip', () => {
        const timestamp =
            'Fri, 30 Oct 2026 12:00:00 GMT (<img src=x onerror=alert(1)>)'
        // Date parsing accepts parenthesized comments containing markup.
        expect(new Date(timestamp).getTime()).toBe(
            new Date('2026-10-30T12:00:00Z').getTime()
        )
        document.body.innerHTML =
            '<time-renderer timestamp="Fri, 30 Oct 2026 12:00:00 GMT (&lt;img src=x onerror=alert(1)&gt;)"></time-renderer>'
        const element = document.querySelector('time-renderer')!
        expect(element.getAttribute('timestamp')).toBe(timestamp)
        expect(element.textContent).toContain(`Original: ${timestamp}`)
        expect(element.querySelector('img, [onerror]')).toBeNull()

        const trigger = element.querySelector<HTMLElement>('[interestfor]')!
        expect(trigger.textContent).toBe('2026-10-30 12:00:00')
        const tooltip = document.getElementById(
            trigger.getAttribute('interestfor')!
        )!
        tooltip.showPopover = jest.fn()
        jest.spyOn(tooltip, 'matches').mockReturnValue(false)
        trigger.dispatchEvent(new MouseEvent('pointerover', { bubbles: true }))

        expect(tooltip.showPopover).toHaveBeenCalledTimes(1)
        expect(tooltip.textContent).toContain(`Original: ${timestamp}`)
        expect(tooltip.querySelector('img, [onerror]')).toBeNull()
    })

    test.each([
        ['full', '2026-10-30 12:00:00'],
        ['date', 'Oct 30, 2026'],
        ['time', '12:00:00 PM'],
    ])('preserves the %s format', (format, expected) => {
        const element = render('2026-10-30T12:00:00Z')
        element.setAttribute('format', format)
        expect(element.querySelector('[interestfor]')!.textContent).toBe(
            expected
        )
    })

    test('preserves relative display and timezone updates', () => {
        const element = render('2026-10-30T12:00:00Z')
        element.setAttribute('relative', '')
        expect(element.querySelector('[interestfor]')!.textContent).toBe(
            '2 hours ago'
        )
        element.removeAttribute('relative')
        window.dispatchEvent(
            new CustomEvent('timezone-changed', {
                detail: { timezone: 'America/New_York' },
            })
        )
        expect(element.querySelector('[interestfor]')!.textContent).toBe(
            '2026-10-30 08:00:00'
        )
        expect(element.textContent).toContain('Timezone: America/New_York')
        expect(window.maestro.refreshSharedTooltips).toHaveBeenCalledTimes(1)
    })

    test('keeps markup inert when the timestamp attribute changes', () => {
        const element = render('2026-10-30T12:00:00Z')
        const timestamp =
            'Fri, 30 Oct 2026 13:00:00 GMT (<img src=x onerror=alert(1)>)'
        element.setAttribute('timestamp', timestamp)
        expect(element.querySelector('[interestfor]')!.textContent).toBe(
            '2026-10-30 13:00:00'
        )
        expect(element.textContent).toContain(`Original: ${timestamp}`)
        expect(element.querySelector('img, [onerror]')).toBeNull()
    })

    test('preserves empty and invalid date displays', () => {
        const element = render('')
        expect(element.textContent).toBe('-')
        element.setAttribute('timestamp', '<img src=x onerror=alert(1)>')
        expect(element.querySelector('nve-badge')!.textContent).toBe(
            'Invalid date'
        )
        expect(element.querySelector('img, [onerror]')).toBeNull()
    })
})
