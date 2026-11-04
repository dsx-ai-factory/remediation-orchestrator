// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, test } from '@jest/globals'
import { escapeHtml } from './html-utils'

describe('escapeHtml', () => {
    test('escapes quotes so the result is safe inside an attribute', () => {
        expect(escapeHtml(`<a title="x" alt='y'>&`)).toBe(
            '&lt;a title=&quot;x&quot; alt=&#39;y&#39;&gt;&amp;'
        )
    })
})
