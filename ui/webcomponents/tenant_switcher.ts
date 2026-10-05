// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

type TenantOption = {
    UUID: string
    ID: string
    DisplayName: string
    Label: string
    QueryValue: string
    Status: string
}

const RECENT_TENANT_UUIDS_STORAGE_KEY = 'maestro.recentTenantUUIDs.v1'
const MAX_RECENT_TENANTS = 5

class TenantSwitcher extends HTMLElement {
    private tenants: TenantOption[] = []
    private currentTenantUUID = ''
    private currentLabel = ''
    private recentTenantUUIDs: string[] = []

    static get observedAttributes(): string[] {
        return ['tenants', 'current-tenant-uuid', 'current-label']
    }

    connectedCallback(): void {
        this.style.position = 'relative'
        this.update()
    }

    attributeChangedCallback(
        name: string,
        oldValue: string | null,
        newValue: string | null
    ): void {
        if (oldValue === newValue) return
        if (
            name === 'tenants' ||
            name === 'current-tenant-uuid' ||
            name === 'current-label'
        ) {
            if (this.isConnected) {
                this.update()
            }
        }
    }

    private update(): void {
        this.parseAttributes()
        this.recentTenantUUIDs = this.loadRecentTenantUUIDs()
        this.recordTenantVisit(this.currentTenantUUID)
        this.render()
    }

    private parseAttributes(): void {
        const tenantsAttr = this.getAttribute('tenants')
        if (tenantsAttr) {
            this.tenants = JSON.parse(tenantsAttr)
        } else {
            this.tenants = []
        }
        this.currentTenantUUID = this.getAttribute('current-tenant-uuid') || ''
        this.currentLabel = this.getAttribute('current-label') || ''
    }

    private render(): void {
        const dropdownId = 'tenant-switcher-dropdown'
        const current = this.currentTenant()
        const label = current?.Label || this.currentLabel || 'Select tenant'

        this.innerHTML = `
            <nve-button
                role="button"
                popovertarget="${dropdownId}"
                container="flat"
                aria-label="${this.escapeHtml(`Switch tenant: ${label}`)}"
                style="max-width: min(28rem, 40vw);"
            >
                <span
                    nve-text="truncate"
                    title="${this.escapeHtml(label)}"
                    style="min-width: 0;"
                >${this.escapeHtml(label)}</span>
                <nve-icon name="caret" direction="down" size="sm"></nve-icon>
            </nve-button>
            <nve-dropdown
                id="${dropdownId}"
                aria-label="Tenant switcher"
            >
                <div
                    data-tenant-dropdown-content
                    nve-layout="column gap:xs pad:xs"
                    style="width: 60ch; min-width: min(320px, calc(100vw - 2rem)); max-width: calc(100vw - 2rem); overflow-x: hidden;"
                >
                    <nve-input style="--control-width: 100%; --min-width: 100%;">
                        <nve-icon-button
                            icon-name="search"
                            container="flat"
                            readonly
                        ></nve-icon-button>
                        <input
                            data-tenant-search
                            type="search"
                            aria-label="Search all tenants"
                            placeholder="Search all tenants..."
                            autocomplete="off"
                        />
                    </nve-input>
                    <div
                        data-tenant-list-heading
                        nve-text="body xs semibold muted"
                    >
                        Recently visited
                    </div>
                    <nve-menu
                        role="menu"
                        aria-label="Tenant options"
                        data-tenant-list
                        style="--width: 100%; --min-width: 100%; --max-height: 360px;"
                    >
                        ${this.tenantOptionsByRecentVisit()
                            .map((tenant) => {
                                return this.renderTenantItem(tenant)
                            })
                            .join('')}
                    </nve-menu>
                    <div
                        data-tenant-empty-state
                        ${this.recentTenantUUIDs.length > 0 ? 'hidden' : ''}
                        nve-layout="pad:sm"
                        nve-text="body sm muted"
                    >
                        No recently visited tenants
                    </div>
                    <nve-divider></nve-divider>
                    <nve-menu
                        role="menu"
                        aria-label="Tenant actions"
                        data-tenant-footer
                        style="--min-width: 100%;"
                    >
                        <nve-menu-item>
                            <a href="/tenants">Manage tenants</a>
                        </nve-menu-item>
                    </nve-menu>
                </div>
            </nve-dropdown>
        `

        this.setupEventListeners()
    }

    private currentTenant(): TenantOption | null {
        return (
            this.tenants.find((tenant) => {
                return tenant.UUID === this.currentTenantUUID
            }) || null
        )
    }

    private loadRecentTenantUUIDs(): string[] {
        const stored = localStorage.getItem(RECENT_TENANT_UUIDS_STORAGE_KEY)
        if (!stored) return []

        let parsed: unknown
        try {
            parsed = JSON.parse(stored)
        } catch {
            localStorage.removeItem(RECENT_TENANT_UUIDS_STORAGE_KEY)
            return []
        }
        if (!Array.isArray(parsed)) {
            localStorage.removeItem(RECENT_TENANT_UUIDS_STORAGE_KEY)
            return []
        }

        const activeTenantUUIDs = new Set(
            this.tenants.map((tenant) => {
                return tenant.UUID
            })
        )
        const recentTenantUUIDs: string[] = []
        for (const tenantUUID of parsed) {
            if (
                typeof tenantUUID === 'string' &&
                activeTenantUUIDs.has(tenantUUID) &&
                !recentTenantUUIDs.includes(tenantUUID)
            ) {
                recentTenantUUIDs.push(tenantUUID)
            }
            if (recentTenantUUIDs.length === MAX_RECENT_TENANTS) break
        }
        return recentTenantUUIDs
    }

    private recordTenantVisit(tenantUUID: string): void {
        if (
            !tenantUUID ||
            !this.tenants.some((tenant) => {
                return tenant.UUID === tenantUUID
            })
        ) {
            return
        }
        this.recentTenantUUIDs = [
            tenantUUID,
            ...this.recentTenantUUIDs.filter((recentTenantUUID) => {
                return recentTenantUUID !== tenantUUID
            }),
        ].slice(0, MAX_RECENT_TENANTS)
        localStorage.setItem(
            RECENT_TENANT_UUIDS_STORAGE_KEY,
            JSON.stringify(this.recentTenantUUIDs)
        )
    }

    private removeRecentTenant(tenantUUID: string): void {
        this.recentTenantUUIDs = this.recentTenantUUIDs.filter(
            (recentTenantUUID) => {
                return recentTenantUUID !== tenantUUID
            }
        )
        localStorage.setItem(
            RECENT_TENANT_UUIDS_STORAGE_KEY,
            JSON.stringify(this.recentTenantUUIDs)
        )
    }

    private tenantOptionsByRecentVisit(): TenantOption[] {
        const recentOrder = new Map(
            this.recentTenantUUIDs.map((tenantUUID, index) => {
                return [tenantUUID, index] as const
            })
        )
        return [...this.tenants].sort((left, right) => {
            const leftIndex = recentOrder.get(left.UUID)
            const rightIndex = recentOrder.get(right.UUID)
            if (leftIndex !== undefined && rightIndex !== undefined) {
                return leftIndex - rightIndex
            }
            if (leftIndex !== undefined) return -1
            if (rightIndex !== undefined) return 1
            return 0
        })
    }

    private renderTenantItem(tenant: TenantOption): string {
        const isCurrent = tenant.UUID === this.currentTenantUUID
        const isRecent = this.recentTenantUUIDs.includes(tenant.UUID)
        const subtitle = tenant.Status || tenant.UUID
        return `
            <nve-menu-item
                role="menuitem"
                type="button"
                data-tenant-row
                data-tenant-uuid="${this.escapeHtml(tenant.UUID)}"
                data-tenant-query-value="${this.escapeHtml(tenant.QueryValue)}"
                data-tenant-search-text="${this.escapeHtml(this.searchText(tenant))}"
                ${isRecent ? '' : 'hidden'}
                ${isCurrent ? 'selected' : ''}
                ${isCurrent ? 'aria-current="true"' : ''}
                style="${isRecent ? '' : 'display: none; '}width: 100%; min-width: 0;"
            >
                <span
                    nve-layout="column gap:xxs"
                    style="width: 100%; min-width: 0;"
                >
                    <span
                        nve-text="body sm"
                        style="white-space: normal; overflow-wrap: anywhere;"
                    >${this.escapeHtml(tenant.Label)}</span>
                    <span nve-text="body xs muted">${this.escapeHtml(subtitle)}</span>
                </span>
                <nve-icon-button
                    slot="suffix"
                    role="button"
                    type="button"
                    size="sm"
                    container="inline"
                    style="pointer-events: auto;"
                    icon-name="cancel"
                    aria-label="${this.escapeHtml(`Remove ${tenant.Label} from recently visited`)}"
                    title="Remove from recently visited"
                    data-remove-recent-tenant
                    ${isRecent ? '' : 'hidden'}
                ></nve-icon-button>
            </nve-menu-item>
        `
    }

    private setupEventListeners(): void {
        const dropdown = this.querySelector('nve-dropdown')
        if (!dropdown) {
            throw new Error('tenant switcher dropdown not found')
        }
        const searchInput = this.querySelector<HTMLInputElement>(
            '[data-tenant-search]'
        )
        if (!searchInput) {
            throw new Error('tenant switcher search input not found')
        }

        dropdown.addEventListener('open', () => {
            searchInput.value = ''
            this.applyTenantFilter('')
            searchInput.focus()
        })
        searchInput.addEventListener('input', () => {
            this.applyTenantFilter(searchInput.value)
        })
        searchInput.addEventListener('click', (event) => {
            event.stopPropagation()
        })
        searchInput.addEventListener('keydown', (event) => {
            event.stopPropagation()
        })
        const removeRecentTenantButtons = this.querySelectorAll(
            '[data-remove-recent-tenant]'
        )
        removeRecentTenantButtons.forEach((button) => {
            button.addEventListener('click', (event) => {
                event.stopPropagation()
                const tenantRow = button.closest('[data-tenant-row]')
                if (!tenantRow) {
                    throw new Error('tenant switcher tenant row not found')
                }
                const tenantUUID =
                    tenantRow.getAttribute('data-tenant-uuid') || ''
                if (!tenantUUID) {
                    throw new Error('tenant switcher tenant UUID not found')
                }
                this.removeRecentTenant(tenantUUID)
                this.applyTenantFilter(searchInput.value)
            })
        })
        const menuItems = this.querySelectorAll(
            'nve-menu-item[data-tenant-uuid]'
        )
        menuItems.forEach((item) => {
            item.addEventListener('click', (event) => {
                const path = event.composedPath() as Element[]
                if (
                    path.some(
                        (el) =>
                            typeof el.hasAttribute === 'function' &&
                            el.hasAttribute('data-remove-recent-tenant')
                    )
                ) {
                    return
                }
                const tenantUUID = item.getAttribute('data-tenant-uuid') || ''
                const queryValue =
                    item.getAttribute('data-tenant-query-value') || ''
                if (
                    !tenantUUID ||
                    !queryValue ||
                    tenantUUID === this.currentTenantUUID
                ) {
                    return
                }
                this.recordTenantVisit(tenantUUID)
                sessionStorage.setItem('selectedTenantUUID', tenantUUID)
                sessionStorage.setItem('selectedTenantID', queryValue)

                const url = new URL(window.location.href)
                url.searchParams.set('tenant', queryValue)
                window.location.href = url.pathname + url.search + url.hash
            })
        })
    }

    private applyTenantFilter(query: string): void {
        const tenantRows =
            this.querySelectorAll<HTMLElement>('[data-tenant-row]')
        const listHeading = this.querySelector<HTMLElement>(
            '[data-tenant-list-heading]'
        )
        if (!listHeading) {
            throw new Error('tenant switcher list heading not found')
        }
        const isSearching = this.normalizeSearchText(query) !== ''
        listHeading.textContent = isSearching
            ? 'Search results'
            : 'Recently visited'
        const recentTenantUUIDs = new Set(this.recentTenantUUIDs)
        let visibleCount = 0

        tenantRows.forEach((tenantRow) => {
            const searchText =
                tenantRow.getAttribute('data-tenant-search-text') || ''
            const tenantUUID = tenantRow.getAttribute('data-tenant-uuid') || ''
            const isVisible = isSearching
                ? this.fuzzyMatch(query, searchText)
                : recentTenantUUIDs.has(tenantUUID)
            const removeRecentTenantButton =
                tenantRow.querySelector<HTMLElement>(
                    '[data-remove-recent-tenant]'
                )
            if (!removeRecentTenantButton) {
                throw new Error(
                    'tenant switcher remove recent tenant button not found'
                )
            }
            removeRecentTenantButton.hidden = !recentTenantUUIDs.has(tenantUUID)
            tenantRow.hidden = !isVisible
            tenantRow.style.display = isVisible ? '' : 'none'
            if (isVisible) visibleCount += 1
        })

        const emptyState = this.querySelector<HTMLElement>(
            '[data-tenant-empty-state]'
        )
        if (!emptyState) {
            throw new Error('tenant switcher empty state not found')
        }
        emptyState.textContent = isSearching
            ? 'No tenants found'
            : 'No recently visited tenants'
        emptyState.hidden = visibleCount > 0
    }

    private fuzzyMatch(query: string, value: string): boolean {
        const normalizedQuery = this.normalizeSearchText(query)
        if (!normalizedQuery) return true

        const words = this.normalizeSearchText(value).split(' ').filter(Boolean)
        return normalizedQuery.split(' ').every((token) => {
            return words.some((word) => {
                return (
                    word.includes(token) ||
                    (token.length >= 3 && this.isSubsequence(token, word))
                )
            })
        })
    }

    private isSubsequence(needle: string, haystack: string): boolean {
        let needleIndex = 0
        for (const char of haystack) {
            if (char === needle[needleIndex]) {
                needleIndex += 1
                if (needleIndex === needle.length) return true
            }
        }
        return needle.length === 0
    }

    private normalizeSearchText(value: string): string {
        return value
            .toLowerCase()
            .replace(/[^a-z0-9]+/g, ' ')
            .trim()
    }

    private searchText(tenant: TenantOption): string {
        return [
            tenant.ID,
            tenant.DisplayName,
            tenant.Label,
            tenant.QueryValue,
            tenant.UUID,
            tenant.Status,
        ].join(' ')
    }

    private escapeHtml(str: string): string {
        const div = document.createElement('div')
        div.textContent = str
        return div.innerHTML.replace(/"/g, '&quot;')
    }
}

export default function registerTenantSwitcher(): void {
    customElements.define('tenant-switcher', TenantSwitcher)
}
