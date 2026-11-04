// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, test } from '@jest/globals'
import { getCallContext } from './repl_call_context.js'

describe('REPL call context', function callContextTests() {
    test.each([
        ['mod.fn(', 0],
        ['mod.fn({}, ', 1],
        ['mod.fn({}, req', 1],
        ['mod.fn("a,b", ', 1],
        ['mod.fn({"a": 1, "b": [2, 3]}, ', 1],
        ['mod.fn(other(1, 2), {}, ', 2],
        ['mod.fn(\n    {},\n    ', 1],
        ['mod.fn(a == b, ', 1],
    ])(
        'counts completed positional arguments in %s',
        function countArguments(source, count) {
            expect(getCallContext(source, source.length)).toEqual({
                name: 'mod.fn',
                positionalCount: count,
                keyword: null,
                keywords: [],
            })
        }
    )

    test('tracks supplied keywords and the keyword being edited', function keywordArguments() {
        const source = 'mod.fn({}, retry=True, attrs='
        expect(getCallContext(source, source.length)).toEqual({
            name: 'mod.fn',
            positionalCount: 1,
            keyword: 'attrs',
            keywords: ['retry', 'attrs'],
        })
    })

    test('uses the innermost open call', function nestedCall() {
        const source = 'mod.outer({}, mod.inner("x", '
        expect(getCallContext(source, source.length)).toEqual({
            name: 'mod.inner',
            positionalCount: 1,
            keyword: null,
            keywords: [],
        })
    })

    test('ignores arguments after the cursor', function cursorInsideCall() {
        const source = 'mod.fn({}, retry=True)'
        expect(getCallContext(source, source.indexOf('retry'))).toEqual({
            name: 'mod.fn',
            positionalCount: 1,
            keyword: null,
            keywords: [],
        })
    })

    test.each(['', 'mod.fn', 'mod.fn({})'])(
        'returns no context outside an open call: %s',
        function noCall(source) {
            expect(getCallContext(source, source.length)).toBeNull()
        }
    )
})
