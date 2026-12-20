// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Only registry-backed links are rendered; these bounds also match the API's
// document contract for saved preferences. Registry query
// parameters identify filtered pages; the current tenant is added to link hrefs.
export function validPinPath(path: unknown): path is string {
    return (
        typeof path === 'string' &&
        new Blob([path]).size <= 256 &&
        path.startsWith('/') &&
        !path.startsWith('//') &&
        !/[\\#\s\p{Cc}]/u.test(path)
    )
}

export class NavigationPreferences {
    private readonly url = '/api/v1/preferences/navigation/pinned-pages'
    private revision = 0
    pins: string[] = []

    constructor(initialJSON: string, revision: number) {
        this.accept(JSON.parse(initialJSON), revision)
    }

    private accept(
        value: { formatVersion: number; pins: string[] },
        revision: number
    ): void {
        if (
            !Number.isSafeInteger(revision) ||
            revision < 0 ||
            value?.formatVersion !== 1 ||
            !Array.isArray(value.pins) ||
            value.pins.length > 128 ||
            !value.pins.every(validPinPath) ||
            new Set(value.pins).size !== value.pins.length
        ) {
            throw new Error('Server returned invalid navigation preferences')
        }
        this.revision = revision
        this.pins = value.pins
    }

    private async read(): Promise<boolean> {
        const response = await window.maestro.fetch(this.url, {
            cache: 'no-store',
            keepalive: true,
        })
        if (response.status === 404) {
            this.revision = 0
            this.pins = []
            return false
        }
        if (!response.ok) throw new Error(`Server returned ${response.status}`)
        const revision = Number(response.headers.get('X-Preference-Revision'))
        const value = await response.json()
        if (revision <= 0)
            throw new Error('Server returned an invalid preference revision')
        this.accept(value, revision)
        return true
    }

    private async write(pins: string[]): Promise<boolean> {
        const revision = this.revision + 1
        const response = await window.maestro.fetch(this.url, {
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': String(revision),
            },
            body: JSON.stringify({ formatVersion: 1, pins }),
            keepalive: true,
        })
        if (response.status === 409) return false
        if (!response.ok) throw new Error(`Server returned ${response.status}`)
        this.revision = revision
        this.pins = pins
        return true
    }

    async setPinned(path: string, pinned: boolean): Promise<void> {
        const updated = function updated(pins: string[]): string[] {
            if (pinned && pins.includes(path)) return pins
            const others = pins.filter((pin) => {
                return pin !== path
            })
            return pinned ? [...others, path] : others
        }
        if (await this.write(updated(this.pins))) return
        // Merge only this action into a fresh snapshot, preserving other tabs'
        // changes instead of replacing them with this page's stale list.
        await this.read()
        if (!(await this.write(updated(this.pins)))) {
            throw new Error('Pinned pages changed elsewhere. Please try again.')
        }
    }
}

export class NavigationLayoutPreferences {
    private readonly url = '/api/v1/preferences/navigation/layout'
    private revision = 0
    position: 'top' | 'side' = 'side'

    constructor(initialJSON: string, revision: number) {
        this.accept(JSON.parse(initialJSON), revision)
    }

    private accept(
        value: { formatVersion: number; position: 'top' | 'side' },
        revision: number
    ): void {
        if (
            !Number.isSafeInteger(revision) ||
            revision < 0 ||
            value?.formatVersion !== 1 ||
            (value.position !== 'top' && value.position !== 'side')
        ) {
            throw new Error(
                'Server returned invalid navigation layout preferences'
            )
        }
        this.revision = revision
        this.position = value.position
    }

    private async read(): Promise<void> {
        const response = await window.maestro.fetch(this.url, {
            cache: 'no-store',
        })
        if (response.status === 404) {
            this.revision = 0
            this.position = 'side'
            return
        }
        if (!response.ok) throw new Error(`Server returned ${response.status}`)
        const revision = Number(response.headers.get('X-Preference-Revision'))
        if (revision <= 0)
            throw new Error('Server returned an invalid preference revision')
        this.accept(await response.json(), revision)
    }

    private async write(position: 'top' | 'side'): Promise<boolean> {
        const revision = this.revision + 1
        const response = await window.maestro.fetch(this.url, {
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': String(revision),
            },
            body: JSON.stringify({ formatVersion: 1, position }),
            keepalive: true,
        })
        if (response.status === 409) return false
        if (!response.ok) throw new Error(`Server returned ${response.status}`)
        this.revision = revision
        this.position = position
        return true
    }

    async setPosition(position: 'top' | 'side'): Promise<void> {
        if (await this.write(position)) return
        // Another tab may have saved since this page loaded. Retry the user's
        // explicit choice against that revision without touching pinned pages.
        await this.read()
        if (!(await this.write(position))) {
            throw new Error(
                'Menu position changed elsewhere. Please try again.'
            )
        }
    }
}
