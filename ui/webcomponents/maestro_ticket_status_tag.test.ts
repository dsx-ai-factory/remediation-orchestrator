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
import registerMaestroTicketStatusTag from './maestro_ticket_status_tag'
import registerMaestroAgentToolTag from './maestro_agent_tool_tag'

beforeEach(() => {
    // The base class calls window.maestro.useSharedTooltip — stub it out.
    ;(window as any).maestro = { useSharedTooltip: jest.fn() }
    registerMaestroTicketStatusTag()
    document.body.innerHTML = ''
})

function render(attrs: string): Element {
    document.body.innerHTML = `<maestro-ticket-status-tag ${attrs}></maestro-ticket-status-tag>`
    return document.querySelector('maestro-ticket-status-tag')!
}

describe('maestro-ticket-status-tag', () => {
    test('base tag keeps dynamic color, label and tooltip values inert', () => {
        registerMaestroAgentToolTag()
        document.body.innerHTML =
            '<div id="maestro-tag-with-tooltip-shared-tooltip"></div>'
        const el = document.createElement('maestro-agent-tool-tag')
        const payload = '<img src=x onerror=alert(1)>'
        el.setAttribute('name', payload)
        el.setAttribute('description', payload)
        el.setAttribute('color', 'red" onmouseover="alert(1)')
        document.body.append(el)
        expect(el.querySelector('nve-badge')!.textContent).toBe(payload)
        expect(el.querySelector('nve-badge')!.getAttribute('color')).toBe(
            'red" onmouseover="alert(1)'
        )
        expect(el.querySelector('img')).toBeNull()
        expect(el.querySelector('[onmouseover], [onerror]')).toBeNull()
        expect(el.querySelector('[data-tooltip-content-id]')).not.toBeNull()
        expect(el.querySelector('div')!.textContent).toBe(payload)
    })
    test.each([false, true])(
        'keeps decoded status markup as text (readonly=%s)',
        (readonly) => {
            const status = '<img src=x onerror=alert(1)>'
            const el = render(
                `status="&lt;img src=x onerror=alert(1)&gt;" ${readonly ? 'readonly' : ''}`
            )
            expect(el.getAttribute('status')).toBe(status)
            expect(el.querySelector('nve-badge')!.textContent).toBe(
                '<img Src=x Onerror=alert(1)>'
            )
            expect(el.querySelector('img')).toBeNull()
            expect(el.querySelector('[onerror]')).toBeNull()
        }
    )

    describe('without ticket-id', () => {
        test('renders badge with known status label', () => {
            const el = render(`status="OPEN"`)
            const badge = el.querySelector('nve-badge')!
            expect(badge.textContent?.trim()).toBe('Open')
            expect(badge.getAttribute('color')).toBe('blue-cobalt')
        })

        test('renders badge for unknown status using title case', () => {
            const el = render(`status="pending review"`)
            const badge = el.querySelector('nve-badge')!
            expect(badge.textContent?.trim()).toBe('Pending Review')
        })

        test('does not render toggletip or icon button', () => {
            const el = render(`status="OPEN"`)
            expect(el.querySelector('nve-toggletip')).toBeNull()
            expect(el.querySelector('nve-icon-button')).toBeNull()
        })
    })

    describe('with ticket-id', () => {
        test('renders badge, icon button, and toggletip', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            expect(el.querySelector('nve-badge')).not.toBeNull()
            expect(el.querySelector('nve-icon-button')).not.toBeNull()
            expect(el.querySelector('nve-toggletip')).not.toBeNull()
        })

        test('icon button popovertarget matches toggletip id', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            const toggletip = el.querySelector('nve-toggletip')!
            const iconButton = el.querySelector('nve-icon-button')!
            expect(iconButton.getAttribute('popovertarget')).toBe(toggletip.id)
        })

        test('toggletip id is derived from ticket id', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            const toggletip = el.querySelector('nve-toggletip')!
            expect(toggletip.id).toBe('maestro-ticket-toggletip-SDO-6588')
        })

        test('toggletip contains ticket id in REPL snippet', () => {
            const el = render(`status="CLOSED" ticket-id="SDO-6588"`)
            const toggletip = el.querySelector('nve-toggletip')!
            expect(toggletip.innerHTML).toContain('SDO-6588')
            expect(toggletip.innerHTML).toContain('jirasm_cwdfw.get_request')
        })

        test('renders correct status label and color', () => {
            const el = render(`status="CLOSED" ticket-id="SDO-6588"`)
            const badge = el.querySelector('nve-badge')!
            expect(badge.textContent?.trim()).toBe('Closed')
            expect(badge.getAttribute('color')).toBe('green-grass')
        })
    })

    describe('readonly', () => {
        test('does not render toggletip even with ticket-id', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588" readonly`)
            expect(el.querySelector('nve-toggletip')).toBeNull()
            expect(el.querySelector('nve-icon-button')).toBeNull()
        })
    })
})
