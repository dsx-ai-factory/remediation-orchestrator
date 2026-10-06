// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// maestro-ticket-status-tag component
// Displays ticket statuses with appropriate colors (no tooltip)

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'
import type { ElementsTagColor } from './types'

type TicketStatusConfig = {
    color: ElementsTagColor
    label: string
}

class MaestroTicketStatusTag extends MaestroTagWithTooltip {
    private _ticketId: string | null = null
    private _toggletipId = ''

    override connectedCallback(): void {
        const value = this.getAttribute('status') || ''
        const normalizedValue = value.toUpperCase().trim()
        const config = TICKET_STATUS_MAP[normalizedValue] ?? {
            color: TICKET_STATUS_DEFAULT.color,
            label: toTitleCase(value) || TICKET_STATUS_DEFAULT.label,
        }
        this._color = config.color
        this._label = config.label
        this._ticketId = this.getAttribute('ticket-id')
        this._toggletipId = `maestro-ticket-toggletip-${this._ticketId}`
        super.connectedCallback()
    }

    protected override render(): void {
        super.render()

        if (!this._ticketId || this._readonly) {
            return
        }

        const toggletip = document.createElement('nve-toggletip')
        toggletip.id = this._toggletipId
        toggletip.setAttribute('position', 'top')
        toggletip.setAttribute('arrow', '')
        toggletip.style.cssText = '--width: 320px;'

        const content = document.createElement('div')
        content.setAttribute('nve-layout', 'column gap:sm')
        content.innerHTML = `
            <span>Ticket status may be out of date if it was updated outside of Remediation Orchestrator.</span>
            <span>Run in REPL to check the live status:</span>
        `
        const pre = document.createElement('pre')
        pre.style.cssText =
            'margin: 0; font-size: var(--nve-ref-font-size-100); white-space: pre-wrap;'
        pre.textContent = `ticket = jirasm_cwdfw.get_request("${this._ticketId}")\nprint("Status: %s" % ticket.status())`
        content.appendChild(pre)
        toggletip.appendChild(content)

        const iconButton = document.createElement('nve-icon-button')
        iconButton.setAttribute('icon-name', 'information-circle-stroke')
        iconButton.setAttribute('container', 'inline')
        iconButton.setAttribute('size', 'sm')
        iconButton.setAttribute('popovertarget', this._toggletipId)
        iconButton.style.verticalAlign = 'middle'

        this.insertBefore(toggletip, this.firstChild)
        this.appendChild(iconButton)
    }
}

function toTitleCase(str: string): string {
    return str
        .toLowerCase()
        .split(' ')
        .map((word) => {
            return word.charAt(0).toUpperCase() + word.slice(1)
        })
        .join(' ')
}

// Register the custom element
export default function registerMaestroTicketStatusTag(): void {
    if (!customElements.get('maestro-ticket-status-tag')) {
        customElements.define(
            'maestro-ticket-status-tag',
            MaestroTicketStatusTag
        )
    }
}

// =============================================================================
// Status Configuration
// =============================================================================

const TICKET_STATUS_DEFAULT: TicketStatusConfig = {
    color: 'gray-slate',
    label: 'Unknown',
}

const TICKET_STATUS_MAP: Record<string, TicketStatusConfig> = {
    OPEN: {
        color: 'blue-cobalt',
        label: 'Open',
    },
    CLOSED: {
        color: 'green-grass',
        label: 'Closed',
    },
    IN_PROGRESS: {
        color: 'blue-sky',
        label: 'In Progress',
    },
    'AWAITING TRIAGE': {
        color: 'orange-pumpkin',
        label: 'Awaiting Triage',
    },
    'CUSTOMER VERIFICATION': {
        color: 'yellow-amber',
        label: 'Customer Verification',
    },
    'WAITING FOR CUSTOMER': {
        color: 'red-tomato',
        label: 'Waiting For Customer',
    },
}
