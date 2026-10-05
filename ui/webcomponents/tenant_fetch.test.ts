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
import {
    navigate,
    TENANT_HEADER,
    TENANT_ID_STORAGE_KEY,
    TENANT_UUID_STORAGE_KEY,
    tenantFetch,
} from './tenant_fetch'

describe('tenantFetch', () => {
    let fetchMock: ReturnType<typeof jest.fn>

    beforeEach(() => {
        fetchMock = jest.fn(async () => {
            return { ok: true, status: 200 } as Response
        })
        globalThis.fetch = fetchMock
        sessionStorage.clear()
        window.history.replaceState({}, '', '/')
    })

    // The tenant the wrapper put on the outgoing request, or null if none. init is
    // undefined when no tenant is resolved, since the wrapper leaves it untouched.
    function sentTenant(): string | null {
        const init = fetchMock.mock.calls[0]?.[1] as RequestInit | undefined
        return (
            (init?.headers as Headers | undefined)?.get(TENANT_HEADER) ?? null
        )
    }

    test('uses the sessionStorage selection when the URL has no tenant param', async () => {
        sessionStorage.setItem(TENANT_UUID_STORAGE_KEY, 'from-storage')
        await tenantFetch('/api/x')
        expect(sentTenant()).toBe('from-storage')
    })

    test('uses the URL ?tenant= param', async () => {
        window.history.replaceState({}, '', '/screen-test/new?tenant=from-url')
        await tenantFetch('/api/x')
        expect(sentTenant()).toBe('from-url')
    })

    test('sends no tenant header on a single-tenant page (no storage, no param)', async () => {
        await tenantFetch('/api/x')
        expect(sentTenant()).toBeNull()
    })

    test('sends no tenant header for a bare ?tenant= with no value', async () => {
        window.history.replaceState({}, '', '/screen-test/new?tenant=')
        await tenantFetch('/api/x')
        expect(sentTenant()).toBeNull()
    })

    test('URL param takes precedence over the sessionStorage selection', async () => {
        sessionStorage.setItem(TENANT_UUID_STORAGE_KEY, 'from-storage')
        window.history.replaceState({}, '', '/?tenant=from-url')
        await tenantFetch('/api/x')
        expect(sentTenant()).toBe('from-url')
    })

    for (const headersInstance of [false, true]) {
        test(`preserves caller request options (Headers=${headersInstance})`, async () => {
            window.history.replaceState({}, '', '/?tenant=page')
            const headers = headersInstance
                ? new Headers({ 'Content-Type': 'application/json' })
                : { 'Content-Type': 'application/json' }
            const signal = new AbortController().signal
            const init = {
                method: 'POST',
                headers,
                body: '{"value":1}',
                signal,
            }
            await tenantFetch('/api/example', init)
            const sent = fetchMock.mock.calls[0][1] as RequestInit
            expect(sent).not.toBe(init)
            expect(sent.headers).not.toBe(headers)
            expect((sent.headers as Headers).get('Content-Type')).toBe(
                'application/json'
            )
            expect((sent.headers as Headers).get(TENANT_HEADER)).toBe('page')
            expect(new Headers(headers).has(TENANT_HEADER)).toBe(false)
            expect(init.headers).toBe(headers)
            expect(sent.method).toBe(init.method)
            expect(sent.body).toBe(init.body)
            expect(sent.signal).toBe(signal)
        })
    }

    test('preserves FormData without supplying its content type', async () => {
        sessionStorage.setItem(TENANT_UUID_STORAGE_KEY, 'page')
        const body = new FormData()
        body.append('reason', 'operator request')
        await tenantFetch('/api/example', { method: 'POST', body })
        const sent = fetchMock.mock.calls[0][1] as RequestInit
        expect(sent.body).toBe(body)
        expect((sent.headers as Headers).has('Content-Type')).toBe(false)
    })
})

describe('navigate', () => {
    beforeEach(() => {
        sessionStorage.clear()
        window.history.replaceState({}, '', '/')
    })

    test('returns the input unchanged on a single-tenant page', () => {
        expect(navigate('/screen-test/new')).toBe('/screen-test/new')
    })

    test('appends ?tenant= from the URL param (URL-first)', () => {
        window.history.replaceState({}, '', '/?tenant=from-url')
        expect(navigate('/nodes/n1')).toBe('/nodes/n1?tenant=from-url')
    })

    test('falls back to the readable-id sessionStorage key', () => {
        sessionStorage.setItem(TENANT_ID_STORAGE_KEY, 'readable-id')
        expect(navigate('/nodes/n1')).toBe('/nodes/n1?tenant=readable-id')
    })

    test('URL param wins over the sessionStorage selection', () => {
        sessionStorage.setItem(TENANT_ID_STORAGE_KEY, 'from-storage')
        window.history.replaceState({}, '', '/?tenant=from-url')
        expect(navigate('/x')).toBe('/x?tenant=from-url')
    })

    test('leaves cross-origin URLs untouched', () => {
        sessionStorage.setItem(TENANT_ID_STORAGE_KEY, 't1')
        expect(navigate('https://evil.example.com/x')).toBe(
            'https://evil.example.com/x'
        )
        expect(navigate('//evil.example.com/x')).toBe('//evil.example.com/x')
    })

    test('does not overwrite a URL that already carries a tenant', () => {
        sessionStorage.setItem(TENANT_ID_STORAGE_KEY, 't1')
        expect(navigate('/x?tenant=explicit')).toBe('/x?tenant=explicit')
    })

    test('preserves existing query and hash', () => {
        sessionStorage.setItem(TENANT_ID_STORAGE_KEY, 't1')
        expect(navigate('/x?a=1#frag')).toBe('/x?a=1&tenant=t1#frag')
    })
})
