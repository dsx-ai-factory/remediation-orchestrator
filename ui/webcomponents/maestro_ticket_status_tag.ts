// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// maestro-ticket-status-tag component
// Displays ticket statuses with appropriate colors and live-status guidance.

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'
import type { ElementsTagColor } from './types'

type TicketStatusConfig = {
    color: ElementsTagColor
    label: string
}

const TICKET_STATUS_TOOLTIP_ID = 'maestro-ticket-status-tooltip'

class MaestroTicketStatusTag extends MaestroTagWithTooltip {
    private _ticketId: string | null = null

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
        this._useSharedTooltip = false
        super.connectedCallback()
    }

    protected override render(): void {
        super.render()

        if (!this._ticketId || this._readonly) {
            return
        }

        window.maestro.useSharedTooltip({
            id: TICKET_STATUS_TOOLTIP_ID,
            contentMaxWidth: 'min(480px, 90vw)',
            position: 'top',
        })

        const content = document.createElement('div')
        content.id = `${this._contentId}-ticket-status`
        content.style.display = 'none'
        const details = document.createElement('div')
        details.setAttribute('nve-layout', 'column gap:sm')
        details.innerHTML = `
            <span>Status may be stale if changed outside Remediation Orchestrator.</span>
            <span>Check the live status in REPL with your Jira module:</span>
        `
        const pre = document.createElement('pre')
        pre.style.cssText =
            'margin: 0; font-size: var(--nve-ref-font-size-100); white-space: pre-wrap;'
        pre.textContent = `ticket = <jira_module>.get_request("${this._ticketId}")\nprint("Status: %s" % ticket.status())`
        details.appendChild(pre)
        content.appendChild(details)

        const badge = this.querySelector<HTMLElement>('nve-badge')
        if (!badge) {
            throw new Error('Ticket status badge failed to render')
        }

        this.prepend(content)
        badge.setAttribute('data-shared-tooltip-id', TICKET_STATUS_TOOLTIP_ID)
        badge.setAttribute('data-tooltip-content-id', content.id)
        badge.setAttribute('tabindex', '0')
        badge.setAttribute(
            'aria-label',
            `Show live status details for ${this._ticketId}`
        )
        badge.style.cursor = 'help'

        const infoIcon = document.createElement('nve-icon')
        infoIcon.setAttribute('name', 'information-circle-stroke')
        infoIcon.setAttribute('size', 'sm')
        badge.prepend(infoIcon)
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
