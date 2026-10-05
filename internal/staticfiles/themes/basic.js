// Basic theme - Simple, clean theme with good contrast
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/basic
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

export const basicHighlighter = tagHighlighter([
    {
        tag: t.keyword,
        class: 'basic-style-keyword',
    },
    {
        tag: [t.name, t.deleted, t.character, t.propertyName, t.macroName],
        class: 'basic-style-name',
    },
    {
        tag: [t.variableName],
        class: 'basic-style-variable',
    },
    {
        tag: [t.function(t.variableName)],
        class: 'basic-style-function',
    },
    {
        tag: [t.labelName],
        class: 'basic-style-label',
    },
    {
        tag: [t.color, t.constant(t.name), t.standard(t.name)],
        class: 'basic-style-constant',
    },
    {
        tag: [t.definition(t.name), t.separator],
        class: 'basic-style-definition',
    },
    {
        tag: [t.brace],
        class: 'basic-style-brace',
    },
    {
        tag: [t.annotation],
        class: 'basic-style-annotation',
    },
    {
        tag: [t.number, t.changed, t.modifier, t.self, t.namespace],
        class: 'basic-style-number',
    },
    {
        tag: [t.typeName, t.className],
        class: 'basic-style-type',
    },
    {
        tag: [t.operator, t.operatorKeyword],
        class: 'basic-style-operator',
    },
    {
        tag: [t.tagName],
        class: 'basic-style-tag',
    },
    {
        tag: [t.squareBracket],
        class: 'basic-style-square-bracket',
    },
    {
        tag: [t.angleBracket],
        class: 'basic-style-angle-bracket',
    },
    {
        tag: [t.attributeName],
        class: 'basic-style-attribute',
    },
    {
        tag: [t.regexp],
        class: 'basic-style-regexp',
    },
    {
        tag: [t.quote],
        class: 'basic-style-quote',
    },
    {
        tag: [t.string],
        class: 'basic-style-string',
    },
    {
        tag: t.link,
        class: 'basic-style-link',
    },
    {
        tag: [t.url, t.escape, t.special(t.string)],
        class: 'basic-style-url',
    },
    {
        tag: [t.meta],
        class: 'basic-style-meta',
    },
    {
        tag: [t.comment],
        class: 'basic-style-comment',
    },
    {
        tag: t.monospace,
        class: 'basic-style-monospace',
    },
    {
        tag: t.strong,
        class: 'basic-style-strong',
    },
    {
        tag: t.emphasis,
        class: 'basic-style-emphasis',
    },
    {
        tag: t.strikethrough,
        class: 'basic-style-strikethrough',
    },
    {
        tag: t.heading,
        class: 'basic-style-heading',
    },
    {
        tag: [
            t.heading1,
            t.heading2,
            t.heading3,
            t.heading4,
            t.heading5,
            t.heading6,
            t.special(t.heading1),
        ],
        class: 'basic-style-heading',
    },
    {
        tag: [t.atom, t.bool, t.special(t.variableName)],
        class: 'basic-style-atom',
    },
    {
        tag: [t.processingInstruction, t.inserted],
        class: 'basic-style-processing',
    },
    {
        tag: [t.contentSeparator],
        class: 'basic-style-content-separator',
    },
    {
        tag: t.invalid,
        class: 'basic-style-invalid',
    },
])
