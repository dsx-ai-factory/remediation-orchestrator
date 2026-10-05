// Material theme - Material Design color palette
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/material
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

export const materialHighlighter = tagHighlighter([
    {
        tag: t.keyword,
        class: 'material-style-keyword',
    },
    {
        tag: [t.name, t.deleted, t.character, t.macroName],
        class: 'material-style-variable',
    },
    {
        tag: [t.propertyName],
        class: 'material-style-property',
    },
    {
        tag: [t.variableName],
        class: 'material-style-variable',
    },
    {
        tag: [t.function(t.variableName)],
        class: 'material-style-function',
    },
    {
        tag: [t.labelName],
        class: 'material-style-keyword',
    },
    {
        tag: [t.color, t.constant(t.name), t.standard(t.name)],
        class: 'material-style-constant',
    },
    {
        tag: [t.definition(t.name), t.separator],
        class: 'material-style-definition',
    },
    {
        tag: [t.brace],
        class: 'material-style-keyword',
    },
    {
        tag: [t.annotation],
        class: 'material-style-annotation',
    },
    {
        tag: [t.number, t.changed, t.modifier, t.self, t.namespace],
        class: 'material-style-number',
    },
    {
        tag: [t.typeName, t.className],
        class: 'material-style-type',
    },
    {
        tag: [t.operator, t.operatorKeyword],
        class: 'material-style-operator',
    },
    {
        tag: [t.tagName],
        class: 'material-style-tag',
    },
    {
        tag: [t.squareBracket],
        class: 'material-style-annotation',
    },
    {
        tag: [t.angleBracket],
        class: 'material-style-angle-bracket',
    },
    {
        tag: [t.attributeName],
        class: 'material-style-attribute',
    },
    {
        tag: [t.regexp],
        class: 'material-style-regexp',
    },
    {
        tag: [t.quote],
        class: 'material-style-string',
    },
    {
        tag: [
            t.processingInstruction,
            t.string,
            t.inserted,
            t.special(t.string),
        ],
        class: 'material-style-string',
    },
    {
        tag: t.link,
        class: 'material-style-link',
    },
    {
        tag: [t.url, t.escape],
        class: 'material-style-constant',
    },
    {
        tag: [t.meta],
        class: 'material-style-meta',
    },
    {
        tag: [t.comment],
        class: 'material-style-comment',
    },
    {
        tag: t.monospace,
        class: 'material-style-monospace',
    },
    {
        tag: t.strong,
        class: 'material-style-strong',
    },
    {
        tag: t.emphasis,
        class: 'material-style-emphasis',
    },
    {
        tag: t.strikethrough,
        class: 'material-style-strikethrough',
    },
    {
        tag: t.heading,
        class: 'material-style-heading',
    },
    {
        tag: [
            t.heading1,
            t.heading2,
            t.heading3,
            t.heading4,
            t.heading5,
            t.heading6,
        ],
        class: 'material-style-heading',
    },
    {
        tag: [t.atom, t.bool, t.special(t.variableName)],
        class: 'material-style-atom',
    },
    {
        tag: [t.contentSeparator],
        class: 'material-style-content-separator',
    },
    {
        tag: t.invalid,
        class: 'material-style-invalid',
    },
])
