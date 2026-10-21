// GitHub theme - GitHub-style syntax highlighting
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/github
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

export const githubHighlighter = tagHighlighter([
    {
        tag: [t.standard(t.tagName), t.tagName],
        class: 'github-style-tag',
    },
    {
        tag: [t.comment, t.bracket],
        class: 'github-style-comment',
    },
    {
        tag: [t.className, t.propertyName],
        class: 'github-style-property',
    },
    {
        tag: [t.variableName, t.attributeName, t.number, t.operator],
        class: 'github-style-variable',
    },
    {
        tag: [t.keyword, t.typeName, t.typeOperator],
        class: 'github-style-keyword',
    },
    {
        tag: [t.string, t.meta, t.regexp],
        class: 'github-style-string',
    },
    {
        tag: [t.name, t.quote],
        class: 'github-style-name',
    },
    {
        tag: [t.heading, t.strong],
        class: 'github-style-heading',
    },
    {
        tag: t.emphasis,
        class: 'github-style-emphasis',
    },
    {
        tag: t.deleted,
        class: 'github-style-deleted',
    },
    {
        tag: [t.atom, t.bool, t.special(t.variableName)],
        class: 'github-style-atom',
    },
    {
        tag: [t.url, t.escape, t.regexp, t.link],
        class: 'github-style-url',
    },
    {
        tag: t.link,
        class: 'github-style-link',
    },
    {
        tag: t.strikethrough,
        class: 'github-style-strikethrough',
    },
    {
        tag: t.invalid,
        class: 'github-style-invalid',
    },
])
