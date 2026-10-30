// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Type definitions
interface TimezoneChangeEventDetail {
    timezone: string
}

type TimezoneChangeEvent = CustomEvent<TimezoneChangeEventDetail>

type TimeFormat = 'date' | 'time' | 'full'

interface DateParts {
    [key: string]: string | undefined
    year?: string
    month?: string
    day?: string
    hour?: string
    minute?: string
    second?: string
    timeZoneName?: string
}

// Shared constants
const TIMEZONE_STORAGE_KEY = 'user-timezone' as const
const TIMEZONE_CHANGED_EVENT = 'timezone-changed' as const
const TIME_RENDERER_TOOLTIP_ID = 'time-renderer-shared-tooltip' as const

// Helper function to get current timezone
function getCurrentTimezone(): string {
    return (
        localStorage.getItem(TIMEZONE_STORAGE_KEY) ||
        Intl.DateTimeFormat().resolvedOptions().timeZone
    )
}

function getShortTimezoneName(timezone: string): string {
    try {
        const formatter = new Intl.DateTimeFormat('en-US', {
            timeZone: timezone,
            timeZoneName: 'short',
        })
        const timezoneName = formatter
            .formatToParts(new Date())
            .find((part) => {
                return part.type === 'timeZoneName'
            })
        return timezoneName?.value ?? ''
    } catch (error) {
        console.warn(
            `Unable to get short timezone name for ${timezone}:`,
            error
        )
        return ''
    }
}

// time-renderer component
class TimeRenderer extends HTMLElement {
    private _timestamp: string | null
    private _timezone: string
    private _boundHandleTimezoneChange: (event: Event) => void
    private _contentId: string

    constructor() {
        super()
        this._timestamp = null
        this._timezone = getCurrentTimezone()
        // Store bound function reference for proper cleanup
        this._boundHandleTimezoneChange = this.handleTimezoneChange.bind(this)
        // Unique ID for tooltip content
        this._contentId = `time-renderer-content-${Math.random().toString(36).substring(2, 11)}`
    }

    static get observedAttributes(): string[] {
        return ['timestamp', 'format', 'relative']
    }

    connectedCallback(): void {
        // Listen for timezone changes
        window.addEventListener(
            TIMEZONE_CHANGED_EVENT,
            this._boundHandleTimezoneChange
        )

        // Register shared tooltip
        window.maestro.useSharedTooltip({ id: TIME_RENDERER_TOOLTIP_ID })

        // Ensure the element has proper display properties
        this.style.display = 'inline-block'
        this.style.position = 'relative'

        // Set initial content to prevent 0px width
        this.textContent = 'Loading...'

        this.render()
    }

    disconnectedCallback(): void {
        window.removeEventListener(
            TIMEZONE_CHANGED_EVENT,
            this._boundHandleTimezoneChange
        )
    }

    attributeChangedCallback(
        name: string,
        oldValue: string | null,
        newValue: string | null
    ): void {
        if (
            (name === 'timestamp' ||
                name === 'format' ||
                name === 'relative') &&
            oldValue !== newValue
        ) {
            if (name === 'timestamp') {
                this._timestamp = newValue
            }
            this.render()
        }
    }

    private handleTimezoneChange(event: Event): void {
        const customEvent = event as TimezoneChangeEvent
        this._timezone = customEvent.detail.timezone
        this.render()
        window.maestro.refreshSharedTooltips()
    }

    private getRelativeTime(date: Date): string {
        const now = Date.now()
        const diffMs = Math.abs(now - date.getTime())
        const isPast = now > date.getTime()

        const seconds = Math.floor(diffMs / 1000)
        const minutes = Math.floor(seconds / 60)
        const hours = Math.floor(minutes / 60)
        const days = Math.floor(hours / 24)
        const weeks = Math.floor(days / 7)

        // For very recent times, use simple format
        if (seconds < 60) {
            return 'just now'
        }
        if (minutes < 60) {
            return isPast ? `${minutes} minutes ago` : `in ${minutes} minutes`
        }

        // Build compound relative time string
        const parts: string[] = []

        if (weeks > 0) {
            parts.push(`${weeks} ${weeks === 1 ? 'week' : 'weeks'}`)
        }

        const remainingDays = days % 7
        if (remainingDays > 0) {
            parts.push(
                `${remainingDays} ${remainingDays === 1 ? 'day' : 'days'}`
            )
        }

        const remainingHours = hours % 24
        if (remainingHours > 0 && weeks < 4) {
            // Only show hours if less than a month
            parts.push(
                `${remainingHours} ${remainingHours === 1 ? 'hour' : 'hours'}`
            )
        }

        const timeStr = parts.join(', ')
        return isPast ? `${timeStr} ago` : `in ${timeStr}`
    }

    private render(): void {
        if (!this._timestamp) {
            this.textContent = '-'
            return
        }

        try {
            // Parse RFC3339Nano timestamp
            const date = new Date(this._timestamp)

            if (isNaN(date.getTime())) {
                this.innerHTML =
                    '<nve-badge container="flat" status="failed">Invalid date</nve-badge>'
                return
            }

            // Check if relative display is requested
            const isRelative = this.hasAttribute('relative')

            // Calculate relative time for display or tooltip
            const relativeTime = this.getRelativeTime(date)

            let displayText: string

            if (isRelative) {
                // Show relative time as the main display
                displayText = relativeTime
            } else {
                // Show absolute time as the main display
                const format =
                    (this.getAttribute('format') as TimeFormat) || 'full'
                let options: Intl.DateTimeFormatOptions

                switch (format) {
                    case 'date':
                        options = {
                            year: 'numeric',
                            month: 'short',
                            day: 'numeric',
                            timeZone: this._timezone,
                        }
                        break
                    case 'time':
                        options = {
                            hour: '2-digit',
                            minute: '2-digit',
                            second: '2-digit',
                            timeZone: this._timezone,
                        }
                        break
                    default: // 'full'
                        options = {
                            year: 'numeric',
                            month: '2-digit',
                            day: '2-digit',
                            hour: '2-digit',
                            minute: '2-digit',
                            second: '2-digit',
                            timeZone: this._timezone,
                            hour12: false,
                        }
                }

                // For the default format, we need to manually format as YYYY-MM-DD HH:mm:ss
                if (format === 'full' || !format) {
                    const formatter = new Intl.DateTimeFormat('en-US', options)
                    const parts = formatter.formatToParts(date)
                    const dateParts: DateParts = {}
                    parts.forEach((part) => {
                        if (part.type !== 'literal') {
                            dateParts[part.type] = part.value
                        }
                    })
                    displayText = `${dateParts.year ?? ''}-${dateParts.month ?? ''}-${dateParts.day ?? ''} ${dateParts.hour ?? ''}:${dateParts.minute ?? ''}:${dateParts.second ?? ''}`
                } else {
                    const formatter = new Intl.DateTimeFormat('en-US', options)
                    displayText = formatter.format(date)
                }
            }

            // Create pretty formatted string with timezone for the tooltip
            const prettyFormatter = new Intl.DateTimeFormat('en-US', {
                weekday: 'long',
                year: 'numeric',
                month: 'long',
                day: 'numeric',
                hour: 'numeric',
                minute: '2-digit',
                second: '2-digit',
                timeZone: this._timezone,
                timeZoneName: 'short',
            })
            const formattedWithTZ = prettyFormatter.format(date)

            // Build tooltip content with hidden div for shared tooltip
            // Show both absolute and relative time in tooltip
            const tooltipContent = document.createElement('div')
            tooltipContent.setAttribute('nve-layout', 'column')
            tooltipContent.setAttribute('nve-text', 'body sm')
            for (const [label, value] of [
                ['Time', formattedWithTZ],
                ['Relative', relativeTime],
                ['Timezone', this._timezone],
                ['Original', this._timestamp],
            ]) {
                const row = document.createElement('span')
                const heading = document.createElement('strong')
                heading.textContent = `${label}:`
                // Valid dates can contain comments with markup; keep values as text.
                row.textContent = ` ${value}`
                row.prepend(heading)
                tooltipContent.appendChild(row)
            }

            // Render with hidden tooltip content and a shared tooltip trigger
            const hiddenContent = document.createElement('div')
            hiddenContent.id = this._contentId
            hiddenContent.style.display = 'none'
            hiddenContent.appendChild(tooltipContent)

            const display = document.createElement('span')
            display.setAttribute('interestfor', TIME_RENDERER_TOOLTIP_ID)
            display.setAttribute('data-tooltip-content-id', this._contentId)
            display.style.cursor = 'help'
            display.textContent = displayText
            this.replaceChildren(hiddenContent, display)
        } catch (error) {
            console.error('Error rendering time:', error)
            this.innerHTML =
                '<nve-badge container="flat" status="failed">Error rendering time</nve-badge>'
        }
    }
}

// Type definitions for timezone selector
interface TimezoneOption {
    value: string
    label: string
}

// timezone-selector component
class TimezoneSelector extends HTMLElement {
    private _rendered: boolean

    constructor() {
        super()
        // Don't use shadow DOM to inherit Tailwind styles
        this._rendered = false
    }

    connectedCallback(): void {
        if (!this._rendered) {
            // Ensure the element has proper display properties
            this.style.position = 'relative'

            this.render()
            this.setupEventListeners()
            this._rendered = true
        }
    }

    private render(): void {
        const currentTimezone = getCurrentTimezone()

        // Curated list of timezones for worldwide coverage with city names
        const timezoneData: TimezoneOption[] = [
            { value: 'UTC', label: 'UTC' },
            // Americas
            { value: 'America/New_York', label: 'New York' },
            { value: 'America/Chicago', label: 'Chicago' },
            { value: 'America/Denver', label: 'Denver' },
            { value: 'America/Los_Angeles', label: 'Santa Clara' },
            { value: 'America/Phoenix', label: 'Phoenix' },
            // Europe
            { value: 'Europe/London', label: 'London' },
            { value: 'Europe/Paris', label: 'Paris' },
            { value: 'Europe/Berlin', label: 'Berlin' },
            { value: 'Europe/Moscow', label: 'Moscow' },
            // Middle East
            { value: 'Asia/Jerusalem', label: 'Jerusalem' },
            // Asia
            { value: 'Asia/Kolkata', label: 'Mumbai' },
            { value: 'Asia/Shanghai', label: 'Beijing' },
            { value: 'Asia/Hong_Kong', label: 'Hong Kong' },
            { value: 'Asia/Singapore', label: 'Singapore' },
            { value: 'Asia/Tokyo', label: 'Tokyo' },
            { value: 'Asia/Seoul', label: 'Seoul' },
            // Pacific
            { value: 'Australia/Sydney', label: 'Sydney' },
            { value: 'Pacific/Auckland', label: 'Auckland' },
        ]

        // Add short timezone names to labels
        const timezones: TimezoneOption[] = timezoneData.map((tz) => {
            const shortName = getShortTimezoneName(tz.value)
            const shortNameLabel = shortName ? ` (${shortName})` : ''
            return {
                value: tz.value,
                label: `${tz.label}${shortNameLabel}`,
            }
        })

        // Clear content
        this.innerHTML = ''

        // If current timezone is not in the list, add it
        const hasCurrentTimezone = timezones.some((tz) => {
            return tz.value === currentTimezone
        })
        if (!hasCurrentTimezone && currentTimezone) {
            timezones.unshift({
                value: currentTimezone,
                label: currentTimezone,
            })
        }

        // Create nve-select element
        const nveSelect = document.createElement('nve-select')
        nveSelect.style.setProperty('--min-width', '180px')

        // Create select element
        const select = document.createElement('select')
        select.setAttribute('aria-label', 'Timezone')
        timezones.forEach((tz) => {
            const option = document.createElement('option')
            option.value = tz.value
            option.textContent = tz.label
            if (tz.value === currentTimezone) {
                option.selected = true
            }
            select.appendChild(option)
        })
        nveSelect.appendChild(select)

        this.appendChild(nveSelect)
    }

    private setupEventListeners(): void {
        const nveSelect = this.querySelector('nve-select')
        if (!nveSelect) return

        nveSelect.addEventListener('change', () => {
            const select = nveSelect.querySelector('select')
            if (!select) return

            const newTimezone = select.value

            // Save to localStorage
            localStorage.setItem(TIMEZONE_STORAGE_KEY, newTimezone)

            // Dispatch custom event
            const timezoneEvent: TimezoneChangeEvent = new CustomEvent(
                TIMEZONE_CHANGED_EVENT,
                {
                    detail: { timezone: newTimezone },
                    bubbles: true,
                    composed: true,
                }
            )
            window.dispatchEvent(timezoneEvent)
        })
    }
}

class TimezoneIndicator extends HTMLElement {
    private readonly _boundHandleTimezoneChange: () => void

    constructor() {
        super()
        this._boundHandleTimezoneChange = this.handleTimezoneChange.bind(this)
    }

    connectedCallback(): void {
        this.setAttribute('nve-text', 'label sm muted')
        window.addEventListener(
            TIMEZONE_CHANGED_EVENT,
            this._boundHandleTimezoneChange
        )
        this.render()
    }

    disconnectedCallback(): void {
        window.removeEventListener(
            TIMEZONE_CHANGED_EVENT,
            this._boundHandleTimezoneChange
        )
    }

    private handleTimezoneChange(): void {
        this.render()
    }

    private render(): void {
        const timezone = getCurrentTimezone()
        const shortName = getShortTimezoneName(timezone)
        const label = shortName || timezone
        this.textContent = label
        this.setAttribute('aria-label', `Timezone: ${timezone}`)
        this.title = `Timezone: ${timezone}`
    }
}

export default function () {
    customElements.define('time-renderer', TimeRenderer)
    customElements.define('timezone-selector', TimezoneSelector)
    customElements.define('timezone-indicator', TimezoneIndicator)
}
