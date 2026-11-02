// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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

        test('does not render tooltip content or information icon', () => {
            const el = render(`status="OPEN"`)
            expect(el.querySelector('[data-tooltip-content-id]')).toBeNull()
            expect(el.querySelector('nve-icon')).toBeNull()
        })
    })

    describe('with ticket-id', () => {
        test('renders information icon inside the badge with a hover tooltip', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            const badge = el.querySelector('nve-badge')!
            expect(badge.querySelector('nve-icon')).not.toBeNull()
            expect(badge.getAttribute('data-shared-tooltip-id')).toBe(
                'maestro-ticket-status-tooltip'
            )
            expect(badge.hasAttribute('interestfor')).toBe(false)
            expect(badge.getAttribute('data-tooltip-content-id')).not.toBeNull()
            expect(badge.getAttribute('tabindex')).toBe('0')
        })

        test('does not use a click trigger', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            expect(el.querySelector('button')).toBeNull()
            expect(el.querySelector('[popovertarget]')).toBeNull()
        })

        test('registers the shared tooltip above the badge', () => {
            render(`status="OPEN" ticket-id="SDO-6588"`)
            expect(window.maestro.useSharedTooltip).toHaveBeenCalledWith(
                expect.objectContaining({
                    contentMaxWidth: 'min(480px, 90vw)',
                    id: 'maestro-ticket-status-tooltip',
                    position: 'top',
                })
            )
        })

        test('tooltip content contains ticket id in REPL snippet', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588"`)
            const contentId = el
                .querySelector('nve-badge')!
                .getAttribute('data-tooltip-content-id')!
            const content = document.getElementById(contentId)!
            expect(content.innerHTML).toContain('SDO-6588')
            expect(content.textContent).toContain('<jira_module>.get_request')
        })

        test('renders correct status label and color', () => {
            const el = render(`status="CLOSED" ticket-id="SDO-6588"`)
            const badge = el.querySelector('nve-badge')!
            expect(badge.textContent?.trim()).toBe('Closed')
            expect(badge.getAttribute('color')).toBe('green-grass')
        })
    })

    describe('readonly', () => {
        test('does not render tooltip content even with ticket-id', () => {
            const el = render(`status="OPEN" ticket-id="SDO-6588" readonly`)
            expect(el.querySelector('[data-tooltip-content-id]')).toBeNull()
            expect(el.querySelector('nve-icon')).toBeNull()
        })
    })
})
