// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { pythonLanguage } from '@codemirror/lang-python'

// Python's call syntax covers Starlark calls, and Lezer recovers unfinished input.
export function getCallContext(source, offset) {
    const prefix = source.slice(0, offset)
    const tree = pythonLanguage.parser.parse(prefix)
    let args = tree.resolveInner(prefix.length, -1)
    while (args) {
        if (args.name === 'ArgList' && args.lastChild?.name !== ')') break
        args = args.parent
    }
    if (!args || args.parent?.name !== 'CallExpression') return null

    const callee = args.parent.firstChild
    const name = prefix.slice(callee.from, callee.to)
    if (!/^\w+(?:\s*\.\s*\w+)*$/.test(name)) return null

    let positionalCount = 0
    let positional = true
    let keyword = null
    const keywords = []
    // Only direct children belong to this call; nested expressions own their commas.
    for (
        let node = args.firstChild.nextSibling;
        node;
        node = node.nextSibling
    ) {
        if (node.name === ',') {
            if (positional) positionalCount++
            positional = true
            keyword = null
        } else if (node.name === 'AssignOp') {
            keyword = prefix.slice(node.prevSibling.from, node.prevSibling.to)
            keywords.push(keyword)
            positional = false
        } else if (node.name === '*' || node.name === '**') {
            // Unpacked values cannot be bound to individual parameters statically.
            positional = false
        }
    }
    return {
        name: name.replace(/\s/g, ''),
        positionalCount,
        keyword,
        keywords,
    }
}
