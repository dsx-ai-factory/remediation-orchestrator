// VSCode theme - Visual Studio Code theme
// Source: https://github.com/uiwjs/react-codemirror/tree/master/themes/vscode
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

export const vscodeHighlighter = tagHighlighter([
    {
        tag: [
            t.keyword,
            t.operatorKeyword,
            t.modifier,
            t.color,
            t.constant(t.name),
            t.standard(t.name),
            t.standard(t.tagName),
            t.special(t.brace),
            t.atom,
            t.bool,
            t.special(t.variableName),
        ],
        class: 'vscode-style-keyword',
    },
    {
        tag: [t.moduleKeyword, t.controlKeyword],
        class: 'vscode-style-control',
    },
    {
        tag: [
            t.name,
            t.deleted,
            t.character,
            t.macroName,
            t.propertyName,
            t.variableName,
            t.labelName,
            t.definition(t.name),
        ],
        class: 'vscode-style-name',
    },
    {
        tag: t.heading,
        class: 'vscode-style-heading',
    },
    {
        tag: [
            t.typeName,
            t.className,
            t.tagName,
            t.number,
            t.changed,
            t.annotation,
            t.self,
            t.namespace,
        ],
        class: 'vscode-style-type',
    },
    {
        tag: [t.function(t.variableName), t.function(t.propertyName)],
        class: 'vscode-style-function',
    },
    {
        tag: [t.number],
        class: 'vscode-style-number',
    },
    {
        tag: [
            t.operator,
            t.punctuation,
            t.separator,
            t.url,
            t.escape,
            t.regexp,
        ],
        class: 'vscode-style-operator',
    },
    {
        tag: [t.regexp],
        class: 'vscode-style-regexp',
    },
    {
        tag: [
            t.special(t.string),
            t.processingInstruction,
            t.string,
            t.inserted,
        ],
        class: 'vscode-style-string',
    },
    {
        tag: [t.angleBracket],
        class: 'vscode-style-bracket',
    },
    {
        tag: t.strong,
        class: 'vscode-style-strong',
    },
    {
        tag: t.emphasis,
        class: 'vscode-style-emphasis',
    },
    {
        tag: t.strikethrough,
        class: 'vscode-style-strikethrough',
    },
    {
        tag: [t.meta, t.comment],
        class: 'vscode-style-comment',
    },
    {
        tag: t.link,
        class: 'vscode-style-link',
    },
    {
        tag: t.invalid,
        class: 'vscode-style-invalid',
    },
])
