// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { afterEach, beforeEach, expect, jest, test } from '@jest/globals'
import registerWaffleChart from './waffle_chart'

registerWaffleChart()

beforeEach(() => {
    document.body.innerHTML = ''
    Object.defineProperty(window, 'maestro', {
        configurable: true,
        value: { refreshSharedTooltips: jest.fn() },
    })
    jest.spyOn(window, 'requestAnimationFrame').mockImplementation(
        function renderImmediately(callback) {
            callback(0)
            return 1
        }
    )
})

afterEach(() => {
    jest.restoreAllMocks()
})

test('nested charts initialize only in the displayed tooltip', () => {
    const chart = document.createElement('waffle-chart')
    chart.setAttribute(
        'nodes',
        JSON.stringify([
            {
                color: 'green',
                tooltipContent: `<waffle-chart nodes='[{"color":"red"},{"color":"green"}]'></waffle-chart>`,
            },
        ])
    )
    document.body.appendChild(chart)
    const trigger = chart.querySelector<HTMLElement>('.waffle-node')!
    trigger.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))

    const content = trigger.querySelector('template')!
    expect(content).not.toBeNull()
    expect(content.content.querySelector('.waffle-container')).toBeNull()

    const displayed = document.createElement('div')
    document.body.appendChild(displayed)
    displayed.innerHTML = content.innerHTML
    expect(displayed.querySelectorAll('.waffle-node')).toHaveLength(2)
    expect(displayed.querySelectorAll('.waffle-container')).toHaveLength(1)

    displayed.innerHTML = content.innerHTML
    expect(displayed.querySelectorAll('.waffle-node')).toHaveLength(2)
})
