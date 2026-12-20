// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Reads a public error message from a JSON or plain-text response.
 * Reads the body once for those media types, so callers must leave it unread.
 * An aborted body read rejects. Otherwise a missing or unreadable message
 * falls back to the HTTP status.
 */
export async function apiErrorMessage(resp: Response): Promise<string> {
    const fallback = resp.statusText || `HTTP ${resp.status}`
    const mediaType = (resp.headers.get('Content-Type') ?? '')
        .split(';')[0]
        .trim()
        .toLowerCase()
    if (mediaType !== 'application/json' && mediaType !== 'text/plain') {
        return fallback
    }
    try {
        const text = (await resp.text()).trim()
        if (mediaType === 'text/plain') return text || fallback
        const body: unknown = JSON.parse(text)
        if (
            typeof body === 'object' &&
            body !== null &&
            'error' in body &&
            typeof body.error === 'string' &&
            body.error !== ''
        ) {
            return body.error
        }
    } catch (error) {
        // A proxy can truncate the stream or send invalid JSON. The caller
        // still needs a status message unless the request was canceled.
        if (error instanceof Error && error.name === 'AbortError') throw error
    }
    return fallback
}
