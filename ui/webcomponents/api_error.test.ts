// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, test } from '@jest/globals'
import { apiErrorMessage } from './api_error'

function fakeResponse(
    body: string,
    contentType: string | null,
    statusText = 'Bad Request',
    status = 400
): Response {
    const headers = new Headers()
    if (contentType !== null) {
        headers.set('Content-Type', contentType)
    }
    return {
        headers,
        status,
        statusText,
        text: async function readBody() {
            return body
        },
    } as unknown as Response
}

describe('apiErrorMessage', () => {
    test.each<[string, string, string | null, string]>([
        ['JSON error', '{"error":"stale"}', 'application/json', 'stale'],
        [
            'JSON error with code',
            '{"error":"stale","code":"conflict"}',
            'application/json',
            'stale',
        ],
        [
            'JSON with parameters and case',
            '{"error":"stale"}',
            'Application/JSON; charset=utf-8',
            'stale',
        ],
        ['empty JSON body', '', 'application/json', 'Bad Request'],
        ['unparseable JSON body', 'oops', 'application/json', 'Bad Request'],
        ['JSON without error', '{}', 'application/json', 'Bad Request'],
        [
            'JSON non-string error',
            '{"error":5}',
            'application/json',
            'Bad Request',
        ],
        ['JSON empty error', '{"error":""}', 'application/json', 'Bad Request'],
        ['JSON null', 'null', 'application/json', 'Bad Request'],
        ['JSON array', '[]', 'application/json', 'Bad Request'],
        [
            'text body',
            'id is required\n',
            'text/plain; charset=utf-8',
            'id is required',
        ],
        ['blank text body', ' \n', 'text/plain; charset=utf-8', 'Bad Request'],
        ['no content type', 'plain failure', null, 'Bad Request'],
        [
            'HTML response',
            '<html>proxy error</html>',
            'text/html',
            'Bad Request',
        ],
    ])('%s', async (_name, body, contentType, want) => {
        expect(await apiErrorMessage(fakeResponse(body, contentType))).toBe(
            want
        )
    })

    test.each<[string, string, string]>([
        ['empty text body', '', 'text/plain'],
        ['unusable JSON body', '{}', 'application/json'],
    ])(
        'falls back to the status code without statusText: %s',
        async (_name, body, contentType) => {
            expect(
                await apiErrorMessage(fakeResponse(body, contentType, '', 502))
            ).toBe('HTTP 502')
        }
    )

    test('uses the HTTP status when reading the body fails', async () => {
        const resp = fakeResponse('', 'application/json', 'Not Found', 404)
        resp.text = async () => {
            throw new TypeError('connection reset')
        }
        await expect(apiErrorMessage(resp)).resolves.toBe('Not Found')
    })

    test('propagates an aborted body read', async () => {
        const resp = fakeResponse('', 'application/json')
        const abort = new DOMException('Request aborted', 'AbortError')
        resp.text = async () => {
            throw abort
        }
        await expect(apiErrorMessage(resp)).rejects.toBe(abort)
    })
})
