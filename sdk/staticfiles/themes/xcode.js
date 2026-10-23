// Xcode theme - Xcode-style theme
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/xcode
// Copyright (c) 2021 uiw
// SPDX-License-Identifier: MIT

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { tagHighlighter, tags as t } from '@lezer/highlight'

export const xcodeHighlighter = tagHighlighter([
    {
        tag: [t.comment, t.quote],
        class: 'xcode-style-comment',
    },
    {
        tag: [t.typeName, t.typeOperator],
        class: 'xcode-style-type',
    },
    {
        tag: t.keyword,
        class: 'xcode-style-keyword',
    },
    {
        tag: [t.string, t.meta],
        class: 'xcode-style-string',
    },
    {
        tag: t.name,
        class: 'xcode-style-name',
    },
    {
        tag: t.variableName,
        class: 'xcode-style-variable',
    },
    {
        tag: [t.definition(t.variableName)],
        class: 'xcode-style-definition',
    },
    {
        tag: [t.regexp, t.link],
        class: 'xcode-style-regexp',
    },
])
