// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
