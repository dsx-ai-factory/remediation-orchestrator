// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import registerTimeRangePicker from './time_range_picker'

beforeEach(() => {
    registerTimeRangePicker()
    document.body.innerHTML = ''
    jest.useFakeTimers()
    jest.setSystemTime(new Date('2026-10-27T12:00:00Z'))
})

afterEach(() => {
    jest.useRealTimers()
    jest.restoreAllMocks()
})

function render(attributes: Record<string, string> = {}): HTMLElement {
    const element = document.createElement('time-range-picker')
    for (const [name, value] of Object.entries(attributes)) {
        element.setAttribute(name, value)
    }
    document.body.appendChild(element)
    return element
}

describe('time-range-picker', () => {
    test('custom range attributes stay inside the date input values', () => {
        const element = render({
            from: '2026-10-01"><img src=x>',
            to: '2026-10-02',
        })

        expect(element.querySelector('img')).toBeNull()
        expect(
            element.querySelector('.from-date-input')?.getAttribute('value')
        ).toBe('2026-10-01"><img src=x>')
    })

    test('preset-only mode hides custom date controls', () => {
        const element = render({
            'quick-filters': '1d,3d,7d,14d,30d',
            value: '1d',
            'preset-only': '',
            'hide-label': '',
        })

        expect(element.querySelector('.time-range-custom')).toBeNull()
        expect(element.querySelector('nve-divider')).toBeNull()
        expect(element.querySelector('.time-range-label')).toBeNull()
        expect(
            element.querySelector('[data-value="1d"]')?.hasAttribute('selected')
        ).toBe(true)
    })

    test('hour presets emit the corresponding date range', () => {
        const element = render({
            'quick-filters': '24h,7d',
            value: '7d',
            'preset-only': '',
        })
        const listener = jest.fn()
        element.addEventListener('change', listener)

        element.querySelector<HTMLElement>('[data-value="24h"]')!.click()

        expect(listener).toHaveBeenCalledTimes(1)
        expect(listener.mock.calls[0][0]).toMatchObject({
            detail: {
                type: 'quick',
                value: '24h',
                from: '2026-10-26',
                to: '2026-10-27',
            },
        })
    })
})

test('validates custom ranges without an application notification client', () => {
    const element = render({ from: '2026-10-20', to: '2026-10-01' })
    const from = element.querySelector<HTMLInputElement>('.from-date-input')!
    const to = element.querySelector<HTMLInputElement>('.to-date-input')!
    const changed = jest.fn()
    element.addEventListener('change', changed)
    to.dispatchEvent(new Event('change'))
    jest.advanceTimersByTime(500)
    expect(to.validity.customError).toBe(true)
    expect(changed).not.toHaveBeenCalled()
    from.value = '2026-09-01'
    from.dispatchEvent(new Event('change'))
    jest.advanceTimersByTime(500)
    expect(to.validity.customError).toBe(false)
    expect(changed).toHaveBeenCalledTimes(1)
})
