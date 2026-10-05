// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * MaestroSystemNodeIdTag - Compact tag displaying system name prefix
 * with a toggletip showing the complete system node ID.
 */

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'

const TAG_COLOR = 'purple-plum' as const

class MaestroSystemNodeIdTag extends MaestroTagWithTooltip {
    private _systemName = ''
    private _systemNodeId = ''
    private _toggletip: HTMLElement | null = null

    override connectedCallback(): void {
        this._systemName = this.getAttribute('system') || ''
        this._systemNodeId = this.getAttribute('node-id') || ''

        this._color = TAG_COLOR
        this._label = this._systemName
        this._useSharedTooltip = false
        super.connectedCallback()
    }

    disconnectedCallback(): void {
        this._toggletip?.remove()
        this._toggletip = null
    }

    protected override render(): void {
        this._toggletip?.remove()
        this._toggletip = null
        super.render()

        if (!this._systemNodeId || this._readonly) {
            return
        }

        const badge = this.querySelector('nve-badge')
        if (!badge) {
            throw new Error('System node ID badge failed to render')
        }

        const toggletipId = `${this._contentId}-toggletip`
        const trigger = document.createElement('button')
        trigger.type = 'button'
        trigger.setAttribute('popovertarget', toggletipId)
        trigger.setAttribute(
            'aria-label',
            `Show full ${this._systemName} system node ID`
        )
        trigger.style.cssText =
            'display: inline-flex; padding: 0; border: 0; border-radius: var(--nve-ref-border-radius-sm); background: transparent;'
        badge.replaceWith(trigger)
        trigger.appendChild(badge)
        // nve-badge sets its own cursor in its shadow root, so set it on the
        // badge host itself. Inline style beats the component's :host rule.
        ;(badge as HTMLElement).style.cursor = 'help'

        const toggletip = document.createElement('nve-toggletip')
        toggletip.id = toggletipId
        toggletip.setAttribute('position', 'right')
        toggletip.setAttribute('arrow', '')

        const value = document.createElement('span')
        value.style.cssText = 'overflow-wrap: anywhere; user-select: text;'
        const systemName = document.createElement('strong')
        systemName.textContent = this._systemName
        value.append(systemName, `: ${this._systemNodeId}`)

        toggletip.appendChild(value)
        document.body.appendChild(toggletip)
        this._toggletip = toggletip
    }
}

export default function registerMaestroSystemNodeIdTag(): void {
    if (!customElements.get('maestro-system-node-id-tag')) {
        customElements.define(
            'maestro-system-node-id-tag',
            MaestroSystemNodeIdTag
        )
    }
}
