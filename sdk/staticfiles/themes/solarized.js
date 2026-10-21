// Solarized theme - Solarized color scheme
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/solarized
// Copyright (c) 2021 uiw
// SPDX-License-Identifier: MIT

// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { tagHighlighter, tags as t } from '@lezer/highlight'

export const solarizedHighlighter = tagHighlighter([
    {
        tag: t.keyword,
        class: 'solarized-style-keyword',
    },
    {
        tag: [t.name, t.deleted, t.character, t.macroName],
        class: 'solarized-style-variable',
    },
    {
        tag: [t.propertyName],
        class: 'solarized-style-function',
    },
    {
        tag: [
            t.processingInstruction,
            t.string,
            t.inserted,
            t.special(t.string),
        ],
        class: 'solarized-style-string',
    },
    {
        tag: [t.function(t.variableName), t.labelName],
        class: 'solarized-style-function',
    },
    {
        tag: [t.color, t.constant(t.name), t.standard(t.name)],
        class: 'solarized-style-constant',
    },
    {
        tag: [t.definition(t.name), t.separator],
        class: 'solarized-style-variable',
    },
    {
        tag: [t.className],
        class: 'solarized-style-class',
    },
    {
        tag: [
            t.number,
            t.changed,
            t.annotation,
            t.modifier,
            t.self,
            t.namespace,
        ],
        class: 'solarized-style-number',
    },
    {
        tag: [t.typeName],
        class: 'solarized-style-type',
    },
    {
        tag: [t.operator, t.operatorKeyword],
        class: 'solarized-style-keyword',
    },
    {
        tag: [t.url, t.escape, t.regexp, t.link],
        class: 'solarized-style-regexp',
    },
    {
        tag: [t.meta, t.comment],
        class: 'solarized-style-comment',
    },
    {
        tag: t.tagName,
        class: 'solarized-style-tag',
    },
    {
        tag: t.strong,
        class: 'solarized-style-strong',
    },
    {
        tag: t.emphasis,
        class: 'solarized-style-emphasis',
    },
    {
        tag: t.link,
        class: 'solarized-style-link',
    },
    {
        tag: t.heading,
        class: 'solarized-style-heading',
    },
    {
        tag: [t.atom, t.bool, t.special(t.variableName)],
        class: 'solarized-style-variable',
    },
    {
        tag: t.invalid,
        class: 'solarized-style-invalid',
    },
    {
        tag: t.strikethrough,
        class: 'solarized-style-strikethrough',
    },
])
