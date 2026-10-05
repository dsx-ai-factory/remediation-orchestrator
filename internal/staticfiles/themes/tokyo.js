// Tokyo theme - Tokyo Night/Day theme
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/tokyo-night
//         https://github.com/uiwjs/react-codemirror/tree/master/themes/tokyo-night-day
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

export const tokyoHighlighter = tagHighlighter([
    {
        tag: t.keyword,
        class: 'tokyo-style-keyword',
    },
    {
        tag: [t.name, t.deleted, t.character, t.macroName],
        class: 'tokyo-style-name',
    },
    {
        tag: [t.propertyName],
        class: 'tokyo-style-property',
    },
    {
        tag: [
            t.processingInstruction,
            t.string,
            t.inserted,
            t.special(t.string),
        ],
        class: 'tokyo-style-string',
    },
    {
        tag: [t.function(t.variableName), t.labelName],
        class: 'tokyo-style-function',
    },
    {
        tag: [t.color, t.constant(t.name), t.standard(t.name)],
        class: 'tokyo-style-constant',
    },
    {
        tag: [t.definition(t.name), t.separator],
        class: 'tokyo-style-definition',
    },
    {
        tag: [t.className],
        class: 'tokyo-style-class',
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
        class: 'tokyo-style-number',
    },
    {
        tag: [t.typeName],
        class: 'tokyo-style-type',
    },
    {
        tag: [t.operator, t.operatorKeyword],
        class: 'tokyo-style-operator',
    },
    {
        tag: [t.url, t.escape, t.regexp, t.link],
        class: 'tokyo-style-regexp',
    },
    {
        tag: [t.meta, t.comment],
        class: 'tokyo-style-comment',
    },
    {
        tag: t.strong,
        class: 'tokyo-style-strong',
    },
    {
        tag: t.emphasis,
        class: 'tokyo-style-emphasis',
    },
    {
        tag: t.link,
        class: 'tokyo-style-link',
    },
    {
        tag: t.heading,
        class: 'tokyo-style-heading',
    },
    {
        tag: [t.atom, t.bool, t.special(t.variableName)],
        class: 'tokyo-style-atom',
    },
    {
        tag: t.invalid,
        class: 'tokyo-style-invalid',
    },
    {
        tag: t.strikethrough,
        class: 'tokyo-style-strikethrough',
    },
])
