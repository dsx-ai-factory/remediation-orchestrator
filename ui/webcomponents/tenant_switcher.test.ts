// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { beforeAll, beforeEach, describe, expect, test } from '@jest/globals'
import registerTenantSwitcher from './tenant_switcher'

const tenant = {
    UUID: 'aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa',
    ID: 'tenant-with-a-long-id',
    DisplayName: 'Tenant with a long display name',
    Label: 'tenant-with-a-long-id - Tenant with a long display name',
    QueryValue: 'tenant-with-a-long-id',
    Status: 'active',
}

beforeAll(() => {
    registerTenantSwitcher()
})

beforeEach(() => {
    document.body.innerHTML = ''
    localStorage.clear()
})

function renderTenantSwitcher(): HTMLElement {
    const switcher = document.createElement('tenant-switcher')
    switcher.setAttribute('tenants', JSON.stringify([tenant]))
    switcher.setAttribute('current-tenant-uuid', tenant.UUID)
    document.body.append(switcher)
    return switcher
}

describe('tenant-switcher sizing', () => {
    test('fits the trigger to its navigation container and truncates the current label', () => {
        const switcher = renderTenantSwitcher()
        const button = switcher.querySelector<HTMLElement>('nve-button')!
        const label = button.querySelector<HTMLElement>('span[title]')!

        expect(button.classList.contains('max-w-full')).toBe(true)
        expect(button.classList.contains('min-w-0')).toBe(true)
        expect(label.title).toBe(tenant.Label)
        expect(label.getAttribute('nve-text')).toBe('truncate')
        expect(label.classList.contains('min-w-0')).toBe(true)
        expect(label.classList.contains('truncate')).toBe(true)
    })

    test('wraps dropdown labels within a responsive character width', () => {
        const switcher = renderTenantSwitcher()
        const dropdownContent = switcher.querySelector<HTMLElement>(
            '[data-tenant-dropdown-content]'
        )!
        const tenantList =
            switcher.querySelector<HTMLElement>('[data-tenant-list]')!
        const tenantLabel = switcher.querySelector<HTMLElement>(
            '[data-tenant-row] [nve-text="body sm"]'
        )!

        expect(dropdownContent.style.width).toBe('60ch')
        expect(dropdownContent.style.minWidth).toBe(
            'min(320px, calc(100vw - 2rem))'
        )
        expect(dropdownContent.style.maxWidth).toBe('calc(100vw - 2rem)')
        expect(dropdownContent.style.overflowX).toBe('hidden')
        expect(tenantList.style.getPropertyValue('--width')).toBe('100%')
        expect(tenantList.style.getPropertyValue('--min-width')).toBe('100%')
        expect(tenantLabel.style.whiteSpace).toBe('normal')
        expect(tenantLabel.style.overflowWrap).toBe('anywhere')
    })
})
