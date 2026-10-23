// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, test } from '@jest/globals'

import { get } from './object_utils.js'

describe('validObject', () => {
    test('valid-object returns object value', () => {
        const sampleObject = { key: 'value' }
        expect(get(sampleObject, 'key', 'default')).toBe('value')
    })
    test('valid-object with null value returns default value', () => {
        const sampleObject = { key: null }
        expect(get(sampleObject, 'key', 'default')).toBe('default')
    })
    test('valid-object with undefined value returns default value', () => {
        const sampleObject = { key: undefined }
        expect(get(sampleObject, 'key', 'default')).toBe('default')
    })
})

describe('invalidErrorObject', () => {
    test('null-or-undefined--object returns default value', () => {
        expect(get(null, 'key', 'default')).toBe('default')
        expect(get(undefined, 'key', 'default')).toBe('default')
    })
    test('object without key returns default value', () => {
        const sampleObject = { missing: 'value' }
        expect(get(sampleObject, 'key', 'default')).toBe('default')
    })
    test('non-object query returns default value', () => {
        const sampleInput = 'string'
        expect(get(sampleInput, 'key', 'default')).toBe('default')
    })
})
