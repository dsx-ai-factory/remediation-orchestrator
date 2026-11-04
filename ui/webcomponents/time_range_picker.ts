// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { escapeHtml } from './html-utils'

/**
 * time-range-picker component
 *
 * A reusable time range picker with quick filter presets and custom date range inputs.
 * Behaves like a vanilla HTML input: dispatches a standard 'change' event when the
 * user selects a time range. The consuming page is responsible for handling the event
 * (e.g., updating URL parameters, triggering HTMX requests).
 *
 * Uses nve-elements: nve-button, nve-button-group, nve-date, nve-divider
 *
 * Attributes:
 *   - quick-filters: Comma-separated list of quick filter options (e.g., "1d,3d,7d,14d,30d,90d")
 *   - value: Active quick filter value (e.g., "7d"). Setting this clears any custom range.
 *   - from: ISO date string (YYYY-MM-DD) for the start of a custom range. Setting this clears the quick filter.
 *   - to: ISO date string (YYYY-MM-DD) for the end of a custom range. Setting this clears the quick filter.
 *   - preset-only: Hides the custom date inputs when the consumer only supports preset ranges.
 *   - hide-label: Hides the visible "Relative Timespan" label while retaining the accessible group label.
 *
 * Events:
 *   - change: Dispatched when the time range changes. Detail contains:
 *     - type: 'quick' | 'custom'
 *     - value: Quick filter value (e.g., "7d") or null for custom
 *     - from: ISO date string (YYYY-MM-DD)
 *     - to: ISO date string (YYYY-MM-DD)
 */

type QuickFilterOption = {
    label: string
    value: string
    durationMs: number
}

const HOUR_MS = 60 * 60 * 1000
const DAY_MS = 24 * HOUR_MS

const DEFAULT_QUICK_FILTERS: QuickFilterOption[] = [
    { label: '1d', value: '1d', durationMs: DAY_MS },
    { label: '3d', value: '3d', durationMs: 3 * DAY_MS },
    { label: '7d', value: '7d', durationMs: 7 * DAY_MS },
    { label: '14d', value: '14d', durationMs: 14 * DAY_MS },
    { label: '30d', value: '30d', durationMs: 30 * DAY_MS },
    { label: '90d', value: '90d', durationMs: 90 * DAY_MS },
]

const LEGACY_CUSTOM_RANGE_RE = /^\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}$/

function parseQuickFilters(filterStr: string): QuickFilterOption[] {
    if (!filterStr) return DEFAULT_QUICK_FILTERS

    return filterStr.split(',').map((f) => {
        const trimmed = f.trim()
        const match = /^(\d+)([hd])$/.exec(trimmed)
        const amount = Number(match?.[1])
        const unitMs = match?.[2] === 'h' ? HOUR_MS : DAY_MS
        return {
            label: trimmed,
            value: trimmed,
            durationMs: Number.isFinite(amount) ? amount * unitMs : 7 * DAY_MS,
        }
    })
}

function formatDate(date: Date): string {
    return date.toISOString().split('T')[0]
}

const CUSTOM_DATE_DEBOUNCE_MS = 500

class TimeRangePicker extends HTMLElement {
    private _quickFilters: QuickFilterOption[] = DEFAULT_QUICK_FILTERS
    private _activeQuickFilter: string | null = null
    private _customFrom: string | null = null
    private _customTo: string | null = null
    private _customDateDebounce: ReturnType<typeof setTimeout> | null = null

    static get observedAttributes(): string[] {
        return [
            'quick-filters',
            'value',
            'from',
            'to',
            'preset-only',
            'hide-label',
        ]
    }

    connectedCallback(): void {
        // attributeChangedCallback fires for initial attributes before this
        // callback during element upgrade, so the state fields are already
        // populated. Only fall back to reading `value` when nothing was
        // set — i.e., an imperative creation path without setAttribute.
        if (!this._activeQuickFilter && !this._customFrom && !this._customTo) {
            const value = this.getAttribute('value')
            if (value?.includes('_')) {
                const [from, to] = value.split('_')
                if (from && to) {
                    this._customFrom = from
                    this._customTo = to
                }
            } else if (value) {
                this._activeQuickFilter = value
            }
        }
        this.render()
        this.attachEventListeners()
    }

    disconnectedCallback(): void {
        if (this._customDateDebounce !== null) {
            clearTimeout(this._customDateDebounce)
            this._customDateDebounce = null
        }
    }

    attributeChangedCallback(
        name: string,
        oldValue: string,
        newValue: string
    ): void {
        if (oldValue !== newValue) {
            switch (name) {
                case 'quick-filters':
                    this._quickFilters = parseQuickFilters(newValue)
                    break
                case 'value':
                    // Legacy consumers encode custom ranges as
                    // "YYYY-MM-DD_YYYY-MM-DD"; parse that shape and populate
                    // the custom-range fields so the element renders the
                    // right inputs without requiring a consumer-side
                    // workaround.
                    if (newValue && LEGACY_CUSTOM_RANGE_RE.test(newValue)) {
                        const [from, to] = newValue.split('_')
                        this._activeQuickFilter = null
                        this._customFrom = from
                        this._customTo = to
                        break
                    }
                    this._activeQuickFilter = newValue
                    break
                case 'from':
                    this._customFrom = newValue || null
                    if (newValue) this._activeQuickFilter = null
                    break
                case 'to':
                    this._customTo = newValue || null
                    if (newValue) this._activeQuickFilter = null
                    break
            }
            if (this.isConnected) {
                this.render()
                this.attachEventListeners()
            }
        }
    }

    private getDateRange(): { from: string; to: string } {
        if (this._customFrom && this._customTo) {
            return { from: this._customFrom, to: this._customTo }
        }
        const now = new Date()
        const activeFilter = this._quickFilters.find(
            (f) => f.value === this._activeQuickFilter
        )
        const durationMs = activeFilter?.durationMs ?? 7 * DAY_MS
        const from = new Date(now.getTime() - durationMs)
        return { from: formatDate(from), to: formatDate(now) }
    }

    private render(): void {
        const { from, to } = this.getDateRange()

        this.innerHTML = `
            <div class="time-range-picker" nve-layout="row gap:md wrap:wrap align:flex-end">
                <div class="time-range-quick">
                    ${this.hasAttribute('hide-label') ? '' : '<label class="time-range-label">Relative Timespan</label>'}
                    <nve-button-group behavior-select="single" size="sm" aria-label="Relative timespan">
                        ${this._quickFilters
                            .map(
                                (f) => `
                            <nve-button
                                class="quick-filter-btn"
                                data-value="${f.value}"
                                data-duration-ms="${f.durationMs}"
                                ${this._activeQuickFilter === f.value ? 'selected' : ''}
                            >${f.label}</nve-button>
                        `
                            )
                            .join('')}
                    </nve-button-group>
                </div>

                ${
                    this.hasAttribute('preset-only')
                        ? ''
                        : `<nve-divider orientation="vertical"></nve-divider>

                <div class="time-range-custom" nve-layout="row gap:sm align:flex-end">
                    <nve-date layout="horizontal-inline">
                        <label>From</label>
                        <input
                            type="date"
                            class="from-date-input"
                            aria-label="From"
                            value="${escapeHtml(from)}"
                        />
                    </nve-date>
                    <nve-date layout="horizontal-inline">
                        <label>To</label>
                        <input
                            type="date"
                            class="to-date-input"
                            aria-label="To"
                            value="${escapeHtml(to)}"
                        />
                    </nve-date>
                </div>`
                }
            </div>

            <style>
                .time-range-label {
                    display: block;
                    font-size: var(--nve-ref-font-size-100);
                    font-weight: var(--nve-ref-font-weight-medium);
                    color: var(--nve-sys-interaction-field-color);
                    text-transform: capitalize;
                    line-height: 1;
                    margin-bottom: var(--nve-ref-space-xs);
                }
                nve-button-group {
                    --height: var(--nve-ref-size-800);
                }
            </style>
        `
    }

    private attachEventListeners(): void {
        this.querySelectorAll('.quick-filter-btn').forEach((btn) => {
            btn.addEventListener('click', this.handleQuickFilterClick)
        })

        const fromInput =
            this.querySelector<HTMLInputElement>('.from-date-input')
        const toInput = this.querySelector<HTMLInputElement>('.to-date-input')

        fromInput?.addEventListener('change', this.handleCustomDateChange)
        toInput?.addEventListener('change', this.handleCustomDateChange)
    }

    private handleQuickFilterClick = (event: Event): void => {
        const btn = event.target as HTMLElement
        const value = btn.getAttribute('data-value')
        const durationMs = parseInt(
            btn.getAttribute('data-duration-ms') || String(7 * DAY_MS),
            10
        )

        if (!value) return

        this._activeQuickFilter = value

        const now = new Date()
        const fromDate = new Date(now.getTime() - durationMs)

        this.dispatchEvent(
            new CustomEvent('change', {
                detail: {
                    type: 'quick',
                    value: value,
                    from: formatDate(fromDate),
                    to: formatDate(now),
                },
                bubbles: true,
            })
        )

        this._customFrom = null
        this._customTo = null
        this.render()
        this.attachEventListeners()
    }

    private handleCustomDateChange = (event: Event): void => {
        // Prevent the native <input> change from bubbling past this host;
        // we re-dispatch a CustomEvent below with structured detail. Without
        // this, listeners on the host receive both a no-detail native Event
        // and the CustomEvent, and any `e.detail.type` access throws.
        event.stopPropagation()

        // Native <input type="date"> fires `change` on each field (month,
        // day, year) as the user types, so a user editing 21→19 in the day
        // field emits an intermediate "01". Debounce until the user has
        // stopped typing, then validate and dispatch once on the settled
        // state.
        if (this._customDateDebounce !== null) {
            clearTimeout(this._customDateDebounce)
        }
        this._customDateDebounce = setTimeout(() => {
            this._customDateDebounce = null
            this.commitCustomDateChange()
        }, CUSTOM_DATE_DEBOUNCE_MS)
    }

    private commitCustomDateChange(): void {
        const fromInput =
            this.querySelector<HTMLInputElement>('.from-date-input')
        const toInput = this.querySelector<HTMLInputElement>('.to-date-input')

        const fromDate = fromInput?.value
        const toDate = toInput?.value

        if (!fromDate || !toDate) return

        if (new Date(fromDate) > new Date(toDate)) {
            window.maestro.displayNotification({
                title: 'Invalid date range',
                description: 'From date must be before or equal to To date.',
                type: 'warning',
            })
            return
        }

        this._activeQuickFilter = null
        this._customFrom = fromDate
        this._customTo = toDate

        this.dispatchEvent(
            new CustomEvent('change', {
                detail: {
                    type: 'custom',
                    value: null,
                    from: fromDate,
                    to: toDate,
                },
                bubbles: true,
            })
        )
    }
}

export default function registerTimeRangePicker(): void {
    if (!customElements.get('time-range-picker')) {
        customElements.define('time-range-picker', TimeRangePicker)
    }
}
