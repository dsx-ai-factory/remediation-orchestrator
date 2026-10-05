// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

export const TENANT_HEADER = 'X-Tenant-UUID'
export const TENANT_UUID_STORAGE_KEY = 'selectedTenantUUID'
export const TENANT_QUERY_PARAM = 'tenant'
export const TENANT_ID_STORAGE_KEY = 'selectedTenantID'

/**
 * Tenant-aware fetch wrapper that injects the X-Tenant-UUID header so API calls
 * carry the current tenant. The tenant comes from the page URL's ?tenant= param,
 * falling back to the switcher's sessionStorage selection; the router resolves
 * either a readable id or a UUID from that header. URL-first so a shared ?tenant=
 * deep-link fetches under the tenant the page is scoped to, not a stale switcher
 * selection. Use this instead of raw fetch() for tenant-scoped routes. A browser
 * navigation cannot send a header, so links carry ?tenant= in the URL directly
 * rather than going through this.
 */
export function tenantFetch(
    input: RequestInfo | URL,
    init?: RequestInit
): Promise<Response> {
    const tenantUUID =
        new URLSearchParams(window.location.search).get(TENANT_QUERY_PARAM) ||
        sessionStorage.getItem(TENANT_UUID_STORAGE_KEY)
    if (tenantUUID) {
        // Clone rather than mutate the caller's init, so their object (and any
        // headers on it) is left untouched.
        init = { ...init }
        init.headers = new Headers(init.headers)
        init.headers.set(TENANT_HEADER, tenantUUID)
    }
    return fetch(input, init)
}

/**
 * Returns a same-origin internal URL with the current tenant appended as
 * ?tenant=, so a programmatic navigation (window.location) preserves the tenant.
 * Resolves the tenant URL-first, then the switcher's sessionStorage selection.
 * External or cross-origin URLs, and URLs that already carry a tenant, are
 * returned unchanged. A browser navigation cannot send a header, so this is how
 * window.location redirects stay tenant-scoped; anchor clicks are handled by the
 * layout interceptor instead.
 */
export function navigate(rawUrl: string): string {
    const tenant =
        new URLSearchParams(window.location.search).get(TENANT_QUERY_PARAM) ||
        sessionStorage.getItem(TENANT_ID_STORAGE_KEY)
    if (!tenant) return rawUrl
    try {
        const url = new URL(rawUrl, window.location.href)
        if (url.origin !== window.location.origin) return rawUrl
        if (url.searchParams.has(TENANT_QUERY_PARAM)) return rawUrl
        url.searchParams.set(TENANT_QUERY_PARAM, tenant)
        return url.pathname + url.search + url.hash
    } catch {
        return rawUrl
    }
}
