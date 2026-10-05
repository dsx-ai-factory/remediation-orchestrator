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
import registerMaestroSystemNodeIdTag from './maestro_system_node_id_tag'

beforeEach(() => {
    ;(window as any).maestro = { useSharedTooltip: jest.fn() }
    registerMaestroSystemNodeIdTag()
    document.body.innerHTML = ''
})

function render(attrs: string): Element {
    document.body.innerHTML = `<maestro-system-node-id-tag ${attrs}></maestro-system-node-id-tag>`
    return document.querySelector('maestro-system-node-id-tag')!
}

describe('maestro-system-node-id-tag', () => {
    test('renders the system name as a purple badge', () => {
        const element = render(`system="slurm" node-id="node-001"`)
        const badge = element.querySelector('nve-badge')!

        expect(badge.textContent?.trim()).toBe('slurm')
        expect(badge.getAttribute('color')).toBe('purple-plum')
    })

    test('opens a selectable toggletip from the badge button', () => {
        const element = render(`system="slurm" node-id="node-001"`)
        const trigger = element.querySelector('button')!
        const toggletip = document.getElementById(
            trigger.getAttribute('popovertarget')!
        )!
        const value = toggletip.querySelector<HTMLElement>('span')!

        expect(trigger.getAttribute('popovertarget')).toBe(toggletip.id)
        expect(toggletip.parentElement).toBe(document.body)
        expect(
            trigger.querySelector<HTMLElement>('nve-badge')!.style.cursor
        ).toBe('help')
        expect(toggletip.getAttribute('position')).toBe('right')
        expect(toggletip.hasAttribute('arrow')).toBe(true)
        expect(toggletip.hasAttribute('closable')).toBe(false)
        expect(toggletip.textContent).toContain('slurm: node-001')
        expect(value.querySelector('strong')?.textContent).toBe('slurm')
        expect(value.querySelector('code')).toBeNull()
        expect(value.style.userSelect).toBe('text')
    })

    test('removes the body-level toggletip when disconnected', () => {
        const element = render(`system="slurm" node-id="node-001"`)
        const toggletipId = element
            .querySelector('button')!
            .getAttribute('popovertarget')!

        element.remove()

        expect(document.getElementById(toggletipId)).toBeNull()
    })

    test('does not register the shared hover tooltip', () => {
        render(`system="slurm" node-id="node-001"`)

        expect(window.maestro.useSharedTooltip).not.toHaveBeenCalled()
    })

    test('does not render a toggletip without a node ID', () => {
        const element = render(`system="slurm"`)

        expect(element.querySelector('button')).toBeNull()
        expect(element.querySelector('nve-toggletip')).toBeNull()
    })

    test('does not render a toggletip when readonly', () => {
        const element = render(`system="slurm" node-id="node-001" readonly`)

        expect(element.querySelector('button')).toBeNull()
        expect(element.querySelector('nve-toggletip')).toBeNull()
    })
})
