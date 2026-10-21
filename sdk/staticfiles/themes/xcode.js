// Xcode theme - Xcode-style theme
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/xcode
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
