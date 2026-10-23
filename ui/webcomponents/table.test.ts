// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import {
    Table,
    accordionURLSearchSignature,
    parseExpandSubrowFromURLSearch,
    refreshPageSizePreferenceExpiry,
    savePageSizePreference,
} from './table'

describe('accordionURLSearchSignature', () => {
    test('empty search', () => {
        expect(accordionURLSearchSignature('')).toBe('0|')
    })

    test('toggle_all true', () => {
        expect(accordionURLSearchSignature('?toggle_all=true')).toBe('1|')
        expect(accordionURLSearchSignature('?toggle_all=TRUE')).toBe('1|')
    })

    test('expand_subrow JSON array sorted in fingerprint', () => {
        const encoded = encodeURIComponent(JSON.stringify(['z', 'a', 'm']))
        expect(accordionURLSearchSignature(`?expand_subrow=${encoded}`)).toBe(
            '0|a,m,z'
        )
    })

    test('repeated expand_subrow params yield empty fingerprint', () => {
        expect(
            accordionURLSearchSignature(
                '?expand_subrow=z&expand_subrow=a&expand_subrow=m'
            )
        ).toBe('0|')
    })

    test('toggle_all with other params ignored for fingerprint', () => {
        expect(
            accordionURLSearchSignature('?page=2&toggle_all=true&sort=name')
        ).toBe('1|')
    })

    test('accepts search without leading ?', () => {
        const encoded = encodeURIComponent(JSON.stringify(['x']))
        expect(accordionURLSearchSignature(`expand_subrow=${encoded}`)).toBe(
            '0|x'
        )
    })
})

describe('parseExpandSubrowFromURLSearch', () => {
    test('json array', () => {
        const q = `?expand_subrow=${encodeURIComponent(JSON.stringify(['x', 'y']))}`
        expect(parseExpandSubrowFromURLSearch(q)).toEqual(['x', 'y'])
    })

    test('repeated expand_subrow params return empty', () => {
        expect(
            parseExpandSubrowFromURLSearch('?expand_subrow=a&expand_subrow=b')
        ).toEqual([])
    })

    test('plain string expand_subrow value returns empty', () => {
        expect(
            parseExpandSubrowFromURLSearch('?expand_subrow=plain-id')
        ).toEqual([])
    })
})

function clearPageSizeCookie(): void {
    document.cookie =
        'maestroTablePageSize=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/'
}

describe('savePageSizePreference', () => {
    beforeEach(clearPageSizeCookie)

    test('writes the global page size cookie', () => {
        savePageSizePreference('100')
        expect(document.cookie).toContain('maestroTablePageSize=100')
    })

    test('rejects a non-numeric selection', () => {
        expect(() => {
            savePageSizePreference('abc')
        }).toThrow(/Invalid page size/)
    })

    test('rejects a non-positive selection', () => {
        expect(() => {
            savePageSizePreference('0')
        }).toThrow(/Invalid page size/)
    })
})

describe('refreshPageSizePreferenceExpiry', () => {
    beforeEach(clearPageSizeCookie)

    test('preserves an existing preference', () => {
        savePageSizePreference('100')
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).toContain('maestroTablePageSize=100')
    })

    test('does not create a cookie when none is set', () => {
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).not.toContain('maestroTablePageSize')
    })

    test('leaves an unparseable value to expire rather than renewing it', () => {
        document.cookie = 'maestroTablePageSize=abc;path=/'
        refreshPageSizePreferenceExpiry()
        expect(document.cookie).toContain('maestroTablePageSize=abc')
    })
})

describe('Table', () => {
    const tableId = 'jest-table'
    const testWindow = window as unknown as {
        htmx?: { process: (element: Element) => void }
        maestro?: { refreshSharedTooltips: () => void; fetch: typeof fetch }
    }
    let processHTMX: ReturnType<typeof jest.fn>

    beforeEach(() => {
        sessionStorage.clear()
        localStorage.clear()
        document.body.innerHTML = ''
        delete (window as unknown as { maestroTables?: unknown }).maestroTables
        window.history.replaceState({}, '', 'http://localhost/')
        processHTMX = jest.fn()
        testWindow.htmx = { process: processHTMX }
        testWindow.maestro = {
            refreshSharedTooltips: jest.fn(),
            fetch: jest.fn<typeof fetch>(),
        }
    })

    afterEach(() => {
        try {
            Table.get(tableId).destroy()
        } catch {
            // not constructed or already destroyed
        }
        jest.restoreAllMocks()
        delete testWindow.htmx
        delete testWindow.maestro
    })

    test('registers on construct and removes on destroy', () => {
        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        const t = new Table(tableId)
        expect(Table.get(tableId)).toBe(t)
        t.destroy()
        expect(() => {
            Table.get(tableId)
        }).toThrow(/not found/)
    })

    // The select lives inside the htmx swap target, so this covers the listener being bound to
    // the surrounding element and still reaching a select that was swapped in.
    test('page size select persists the preference on change', () => {
        clearPageSizeCookie()
        document.body.innerHTML = `<div id="table-${tableId}"><select name="page_size"><option value="50">50</option></select></div>`
        const t = new Table(tableId)

        const select = document.querySelector('select')
        if (!select) {
            throw new Error('page size select was not rendered')
        }
        select.value = '50'
        select.dispatchEvent(new Event('change', { bubbles: true }))

        expect(document.cookie).toContain('maestroTablePageSize=50')
        t.destroy()
    })

    test('column choices survive tags disappearing and returning', () => {
        const storageKey = `table-columns-${tableId}`
        const tagIds = ['tag_domain_switch', 'tag_reason', 'tag_note']

        function loadTable(availableTags: string[]): Table {
            const columns = ['hostname', ...availableTags]
            document.body.innerHTML = `
                <div id="table-${tableId}">
                    <style id="table-col-style-${tableId}"></style>
                    <button id="columns-button-${tableId}"></button>
                    <span id="columns-label-${tableId}"></span>
                    ${columns
                        .map((id) => {
                            return `
                            <nve-grid-column data-col-id="${id}" width="160px" data-col-base-width="160px"></nve-grid-column>
                            <button data-col-toggle="${id}" ${availableTags.includes(id) ? 'data-col-default-hidden' : ''}></button>
                        `
                        })
                        .join('')}
                </div>
            `
            return new Table(tableId)
        }

        function toggleColumn(id: string): void {
            document
                .querySelector<HTMLButtonElement>(`[data-col-toggle="${id}"]`)!
                .click()
        }

        function columnWidth(id: string): string | null {
            return document
                .querySelector(`[data-col-id="${id}"]`)!
                .getAttribute('width')
        }

        const initial = loadTable(tagIds)
        toggleColumn('tag_domain_switch')
        toggleColumn('tag_reason')
        expect(JSON.parse(localStorage.getItem(storageKey)!)).toEqual([
            'tag_note',
        ])
        initial.destroy()

        const withoutTags = loadTable([])
        expect(JSON.parse(localStorage.getItem(storageKey)!)).toEqual([
            'tag_note',
        ])
        expect(
            document.getElementById(`columns-button-${tableId}`)!.dataset
                .hiddenCount
        ).toBe('0')
        expect(
            document.getElementById(`table-col-style-${tableId}`)!.textContent
        ).toBe('')
        toggleColumn('hostname')
        withoutTags.destroy()

        loadTable(tagIds)
        expect(columnWidth('tag_domain_switch')).toBe('160px')
        expect(columnWidth('tag_reason')).toBe('160px')
        expect(columnWidth('tag_note')).toBe('0')
        expect(columnWidth('hostname')).toBe('0')
        expect(
            document.getElementById(`columns-button-${tableId}`)!.dataset
                .hiddenCount
        ).toBe('2')
    })

    test('refresh initializes HTMX behavior on replaced table controls', async () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <div id="table-content-${tableId}"></div>
            </div>
        `
        const table = new Table(tableId)
        testWindow.maestro!.fetch = jest.fn(async () => {
            return {
                ok: true,
                text: async () => '<button hx-get="/?page=2">Next</button>',
            } as Response
        })

        await table.refresh()
        const content = document.getElementById(`table-content-${tableId}`)
        expect(content?.querySelector('[hx-get="/?page=2"]')).not.toBeNull()
        expect(processHTMX).toHaveBeenCalledTimes(1)
        expect(processHTMX).toHaveBeenCalledWith(content)
    })

    test('getSelectedRows reflects checkbox change', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <input type="checkbox"
                    data-role="multiselect-checkbox"
                    data-row-id="row-1"
                    data-secondary-id="sec-a" />
            </div>
        `
        const table = new Table(tableId)
        expect(table.getSelectedRows()).toEqual([])

        const cb = document.querySelector<HTMLInputElement>(
            `[data-role="multiselect-checkbox"]`
        )!
        cb.checked = true
        cb.dispatchEvent(new Event('change', { bubbles: true }))

        expect(table.getSelectedRows()).toEqual([
            { id: 'row-1', secondary: 'sec-a', status: '' },
        ])
    })

    test('clearSelections empties stored selection', () => {
        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        const table = new Table(tableId)
        sessionStorage.setItem(
            `table-multiselect-${tableId}`,
            JSON.stringify([{ id: 'x', secondary: '' }])
        )
        table.clearSelections()
        expect(table.getSelectedRows()).toEqual([])
    })

    test('updates bulk action bar rendered outside the table container', () => {
        document.body.innerHTML = `
            <div id="table-${tableId}">
                <input type="checkbox"
                    data-role="multiselect-checkbox"
                    data-row-id="row-1"
                    data-secondary-id="sec-a" />
            </div>
            <div id="bulk-actions-wrapper-${tableId}" class="fade-hidden">
                <strong id="selected-count-${tableId}">0</strong>
                <span id="hidden-count-${tableId}"></span>
                <button data-label="Cancel Workflow">Cancel Workflow</button>
            </div>
        `
        new Table(tableId)

        const cb = document.querySelector<HTMLInputElement>(
            `[data-role="multiselect-checkbox"]`
        )!
        cb.checked = true
        cb.dispatchEvent(new Event('change', { bubbles: true }))

        expect(
            document
                .getElementById(`bulk-actions-wrapper-${tableId}`)
                ?.classList.contains('fade-visible')
        ).toBe(true)
        expect(
            document.getElementById(`selected-count-${tableId}`)?.textContent
        ).toBe('1')
        expect(document.querySelector('[data-label]')?.textContent).toBe(
            'Cancel Workflow'
        )
    })

    function deferredRow(id: string): string {
        return `<nve-grid-row>
            <button data-role="subrow-toggle" data-row-id="${id}">Expand</button>
            <nve-grid-cell class="subrow-content">
                <template data-role="subrow-template"><input aria-label="Detail ${id}" value="original"></template>
            </nve-grid-cell>
        </nve-grid-row>`
    }

    function deferredTable(): void {
        document.body.innerHTML = `<div id="table-${tableId}">
            <div id="table-container-${tableId}">
                <input name="toggle_all" class="filter-input" disabled>
                <button data-role="subrow-expand-collapse-all">Expand all</button>
                <div id="table-content-${tableId}">${deferredRow('row-1')}</div>
            </div>
        </div>`
    }

    test('deferred details initialize once and retain edited content on reopen', () => {
        deferredTable()
        new Table(tableId)
        const toggle = document.querySelector<HTMLButtonElement>(
            '[data-role="subrow-toggle"]'
        )!
        expect(document.querySelector('[aria-label="Detail row-1"]')).toBeNull()
        expect(processHTMX).not.toHaveBeenCalled()
        toggle.click()
        const input = document.querySelector<HTMLInputElement>(
            '[aria-label="Detail row-1"]'
        )!
        expect(input).not.toBeNull()
        input.value = 'edited'
        expect(processHTMX).toHaveBeenCalledTimes(1)
        expect(processHTMX).toHaveBeenCalledWith(input.parentElement)
        expect(window.location.search).toContain('expand_subrow=')
        expect(
            document.querySelector<HTMLInputElement>(
                'input[name="expand_subrow"]'
            )?.value
        ).toBe('["row-1"]')
        toggle.click()
        expect(input.parentElement?.hasAttribute('data-expanded')).toBe(false)
        toggle.click()
        expect(document.querySelector('[aria-label="Detail row-1"]')).toBe(
            input
        )
        expect(input.value).toBe('edited')
        expect(input.parentElement?.hasAttribute('data-expanded')).toBe(true)
        expect(processHTMX).toHaveBeenCalledTimes(1)
    })

    test.each(['url', 'session', 'all'])(
        'deferred details materialize during %s restoration',
        (source) => {
            deferredTable()
            if (source === 'url') {
                window.history.replaceState(
                    {},
                    '',
                    '/?expand_subrow=%5B%22row-1%22%5D'
                )
            } else {
                sessionStorage.setItem(
                    `table-accordion-${tableId}`,
                    JSON.stringify({
                        isToggleAll: source === 'all',
                        toggledIDs: source === 'all' ? [] : ['row-1'],
                        urlSig: '0|',
                    })
                )
            }
            new Table(tableId)
            const input = document.querySelector<HTMLInputElement>(
                '[aria-label="Detail row-1"]'
            )!
            expect(input).not.toBeNull()
            expect(input.parentElement?.hasAttribute('data-expanded')).toBe(
                true
            )
            expect(processHTMX).toHaveBeenCalledTimes(1)
        }
    )

    test('expand all materializes appended details and preserves a collapsed exception', () => {
        deferredTable()
        new Table(tableId)
        const all = document.querySelector<HTMLButtonElement>(
            '[data-role="subrow-expand-collapse-all"]'
        )!
        all.click()
        document
            .querySelector<HTMLButtonElement>('[data-role="subrow-toggle"]')!
            .click()
        const content = document.getElementById(`table-content-${tableId}`)!
        content.insertAdjacentHTML('beforeend', deferredRow('row-2'))
        document.dispatchEvent(
            new CustomEvent('htmx:afterSettle', { detail: { target: content } })
        )
        expect(
            document
                .querySelector('[aria-label="Detail row-1"]')
                ?.parentElement?.hasAttribute('data-expanded')
        ).toBe(false)
        expect(
            document
                .querySelector('[aria-label="Detail row-2"]')
                ?.parentElement?.hasAttribute('data-expanded')
        ).toBe(true)
        expect(processHTMX).toHaveBeenCalledTimes(2)
        all.click()
        all.click()
        expect(processHTMX).toHaveBeenCalledTimes(2)
    })

    test('expand_subrow in URL on page load overwrites existing accordion session', () => {
        const key = `table-accordion-${tableId}`
        sessionStorage.setItem(
            key,
            JSON.stringify({
                isToggleAll: false,
                toggledIDs: ['old-row'],
                urlSig: '0|old-row',
            })
        )

        const enc = encodeURIComponent(JSON.stringify(['new-row']))
        window.history.replaceState(
            {},
            '',
            `http://localhost/?expand_subrow=${enc}`
        )

        document.body.innerHTML = `<div id="table-${tableId}"></div>`
        new Table(tableId)

        const raw = sessionStorage.getItem(key)
        expect(raw).toBeTruthy()
        const parsed = JSON.parse(raw!) as {
            toggledIDs: string[]
            isToggleAll?: boolean
        }
        expect(parsed.isToggleAll).toBe(false)
        expect(parsed.toggledIDs).toEqual(['new-row'])
    })
})
