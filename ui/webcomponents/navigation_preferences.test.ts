// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { beforeEach, expect, jest, test } from '@jest/globals'
import {
    NavigationLayoutPreferences,
    NavigationPreferences,
} from './navigation_preferences'

const fetchPreference = jest.fn<typeof window.maestro.fetch>()
function preferences(pins: string[] = [], revision = 0): NavigationPreferences {
    return new NavigationPreferences(
        JSON.stringify({ formatVersion: 1, pins }),
        revision
    )
}

function response(status: number, pins: string[] = [], revision = 1): Response {
    return {
        ok: status >= 200 && status < 300,
        status,
        headers: {
            get: function get() {
                return String(revision)
            },
        },
        json: async function json() {
            return { formatVersion: 1, pins }
        },
    } as unknown as Response
}

beforeEach(() => {
    fetchPreference.mockReset()
    window.maestro = {
        fetch: fetchPreference,
    } as unknown as typeof window.maestro
})

test('uses the server snapshot without writing an empty document', () => {
    expect(preferences().pins).toEqual([])
    expect(preferences(['/history'], 7).pins).toEqual(['/history'])
    expect(fetchPreference).not.toHaveBeenCalled()
})

test('pin changes merge with newer server state and retain unavailable routes', async () => {
    fetchPreference
        .mockResolvedValueOnce(response(409))
        .mockResolvedValueOnce(
            response(200, ['/history', '/unavailable-module/page'], 8)
        )
        .mockResolvedValueOnce(response(204))
    const saved = preferences(['/history'], 3)
    await saved.setPinned('/history', false)
    expect(saved.pins).toEqual(['/unavailable-module/page'])
    expect(fetchPreference).toHaveBeenLastCalledWith(
        expect.any(String),
        expect.objectContaining({
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': '9',
            },
            body: JSON.stringify({
                formatVersion: 1,
                pins: ['/unavailable-module/page'],
            }),
        })
    )
})

test('a failed save keeps the last saved pins and reports repeated conflicts', async () => {
    fetchPreference
        .mockResolvedValueOnce(response(500))
        .mockResolvedValueOnce(response(409))
        .mockResolvedValueOnce(response(200, ['/history', '/script'], 4))
        .mockResolvedValueOnce(response(409))
    const saved = preferences(['/history'], 3)
    await expect(saved.setPinned('/history', false)).rejects.toThrow('500')
    expect(saved.pins).toEqual(['/history'])
    await expect(saved.setPinned('/history', false)).rejects.toThrow(
        'changed elsewhere'
    )
})

test.each([
    { pins: [], revision: -1 },
    { pins: ['//example.com'], revision: 1 },
    { pins: ['/history', '/history'], revision: 1 },
])('rejects invalid rendered preferences', ({ pins, revision }) => {
    expect(() => {
        return preferences(pins, revision)
    }).toThrow()
})

test('filtered registry paths survive saving and loading preferences', async () => {
    const path = '/screen-test/domains-summary?filter_in_cluster=yes'
    fetchPreference.mockResolvedValueOnce(response(204))
    const saved = preferences()
    await saved.setPinned(path, true)
    expect(fetchPreference).toHaveBeenLastCalledWith(
        expect.any(String),
        expect.objectContaining({
            body: JSON.stringify({ formatVersion: 1, pins: [path] }),
        })
    )
    expect(preferences(saved.pins, 1).pins).toEqual([path])
})

test.each([
    '/history#fragment',
    '/history?filter=yes#fragment',
    '//example.com?filter=yes',
    '/history?filter=white space',
    '/history?filter=\\invalid',
])('invalid paths remain rejected: %s', (path) => {
    expect(() => {
        return preferences([path])
    }).toThrow()
})

function layout(
    position: 'top' | 'side' = 'side',
    revision = 0
): NavigationLayoutPreferences {
    return new NavigationLayoutPreferences(
        JSON.stringify({ formatVersion: 1, position }),
        revision
    )
}

function layoutResponse(
    status: number,
    position: 'top' | 'side' = 'side',
    revision = 1
): Response {
    return {
        ...response(status, [], revision),
        json: async function json() {
            return { formatVersion: 1, position }
        },
    }
}

test('menu position uses the server snapshot without reading or migrating browser storage', () => {
    localStorage.setItem('maestro.menuPosition.v1:anonymous', 'top')
    expect(layout().position).toBe('side')
    expect(layout('top', 3).position).toBe('top')
    expect(fetchPreference).not.toHaveBeenCalled()
})

test('menu position retries a stale revision without changing the pinned document', async () => {
    fetchPreference
        .mockResolvedValueOnce(layoutResponse(409))
        .mockResolvedValueOnce(layoutResponse(200, 'side', 8))
        .mockResolvedValueOnce(layoutResponse(204))
    const saved = layout('side', 1)
    await saved.setPosition('top')
    expect(saved.position).toBe('top')
    expect(fetchPreference).toHaveBeenCalledTimes(3)
    expect(fetchPreference).toHaveBeenNthCalledWith(
        1,
        '/api/v1/preferences/navigation/layout',
        expect.objectContaining({
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': '2',
            },
            body: JSON.stringify({ formatVersion: 1, position: 'top' }),
        })
    )
    expect(fetchPreference).toHaveBeenNthCalledWith(
        2,
        '/api/v1/preferences/navigation/layout',
        { cache: 'no-store' }
    )
    expect(fetchPreference).toHaveBeenLastCalledWith(
        '/api/v1/preferences/navigation/layout',
        expect.objectContaining({
            method: 'PUT',
            headers: {
                'Content-Type': 'application/json',
                'X-Preference-Revision': '9',
            },
            body: JSON.stringify({ formatVersion: 1, position: 'top' }),
        })
    )
})

test('failed menu position saves retain the saved choice and report repeated conflicts', async () => {
    fetchPreference
        .mockResolvedValueOnce(layoutResponse(500))
        .mockResolvedValueOnce(layoutResponse(409))
        .mockResolvedValueOnce(layoutResponse(200, 'side', 4))
        .mockResolvedValueOnce(layoutResponse(409))
    const saved = layout('side', 3)
    await expect(saved.setPosition('top')).rejects.toThrow('500')
    expect(saved.position).toBe('side')
    await expect(saved.setPosition('top')).rejects.toThrow('changed elsewhere')
    expect(saved.position).toBe('side')
})

test.each([
    { formatVersion: 1, position: 'bottom' },
    { formatVersion: 2, position: 'top' },
    { formatVersion: 1, pins: [] },
])('rejects invalid menu position snapshots: %o', (value) => {
    expect(() => {
        return new NavigationLayoutPreferences(JSON.stringify(value), 1)
    }).toThrow()
})

test('a failed conflict retry retains only the refreshed confirmed pins', async () => {
    fetchPreference
        .mockResolvedValueOnce(response(409))
        .mockResolvedValueOnce(response(200, ['/history', '/script'], 4))
        .mockResolvedValueOnce(response(500))
    const saved = preferences(['/history'], 3)
    await expect(saved.setPinned('/history', false)).rejects.toThrow('500')
    expect(saved.pins).toEqual(['/history', '/script'])
})
