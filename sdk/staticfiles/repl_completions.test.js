// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, jest, test } from '@jest/globals'
import {
    isCompatibleCompletionType,
    resolveCompletionObject,
} from './repl_completions.js'

const variables = {
    person: {
        type: 'typed.struct',
        attributes: [
            { name: 'age', type: 'typed.int' },
            {
                name: 'backup_email',
                type: 'typed.optional(typed.struct(...))',
                attributes: [{ name: 'domain', type: 'typed.str' }],
            },
            {
                name: 'email',
                type: 'typed.struct(...)',
                attributes: [{ name: 'domain', type: 'typed.str' }],
            },
        ],
    },
    plain: { type: 'int', value: '42' },
}

describe('REPL completion object resolution', function completionObjectTests() {
    test('preserves the asynchronous documented-module result without a variable fallback', async function documentedFirst() {
        const documented = {
            functions: [{ name: 'lookup', params: [] }],
            constants: [],
            types: [],
        }
        const lookup = jest.fn(async function lookupModule(path) {
            expect(path).toBe('person.email')
            await Promise.resolve()
            return documented
        })
        expect(
            await resolveCompletionObject(lookup, variables, 'person.email')
        ).toBe(documented)
        expect(lookup).toHaveBeenCalledTimes(1)
    })

    test.each([
        ['person', ['age', 'backup_email', 'email']],
        ['person.email', ['domain']],
        ['person.backup_email', ['domain']],
    ])(
        'falls back to the projected attributes for %s after a documented miss',
        async function variableFields(path, names) {
            const lookup = jest.fn(() => Promise.resolve(null))
            const object = await resolveCompletionObject(
                lookup,
                variables,
                path
            )
            expect(lookup).toHaveBeenCalledWith(path)
            expect(object.functions).toEqual([])
            expect(
                object.attributes.map((attribute) => attribute.name)
            ).toEqual(names)
        }
    )

    test.each([
        'missing',
        'plain',
        'person.unknown',
        'person.age',
        'person.email.domain',
    ])('returns no object for %s', async function unknownObject(path) {
        expect(
            await resolveCompletionObject(
                () => Promise.resolve(null),
                variables,
                path
            )
        ).toBeNull()
    })

    test('works for documented modules without session variables', async function noVariables() {
        const module = {
            functions: [],
            constants: [{ name: 'second' }],
            types: [],
        }
        expect(
            await resolveCompletionObject(
                () => Promise.resolve(module),
                null,
                'time'
            )
        ).toBe(module)
    })

    test('does not hide documented lookup failures behind session fields', async function lookupFailure() {
        const error = new Error('module page failed')
        await expect(
            resolveCompletionObject(
                () => Promise.reject(error),
                variables,
                'person'
            )
        ).rejects.toBe(error)
    })
})

describe('REPL contract argument compatibility', function compatibilityTests() {
    test.each([
        'typed.type',
        'typed.struct',
        'typed.list',
        'typed.dict',
        'typed.optional',
    ])(
        'accepts %s for a contract parameter',
        function contractArgument(actual) {
            expect(isCompatibleCompletionType('typed.contract', actual)).toBe(
                true
            )
        }
    )
    test.each(['int', 'string', 'struct', 'list', 'dict'])(
        'rejects %s for a contract parameter',
        function notAContract(actual) {
            expect(isCompatibleCompletionType('typed.contract', actual)).toBe(
                false
            )
        }
    )
    test('retains exact matches, unrestricted parameters and mismatch rejection', function ordinaryTypes() {
        expect(isCompatibleCompletionType('int', 'int')).toBe(true)
        expect(isCompatibleCompletionType('int', 'string')).toBe(false)
        expect(isCompatibleCompletionType(undefined, 'string')).toBe(true)
        expect(isCompatibleCompletionType('any', 'int')).toBe(true)
    })
    test('retains the prototype struct contract/value type-string collision', function sourceLimitation() {
        expect(
            isCompatibleCompletionType('typed.contract', variables.person.type)
        ).toBe(true)
    })
})
