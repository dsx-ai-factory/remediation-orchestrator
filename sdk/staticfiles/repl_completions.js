// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Documented modules keep their asynchronous resolver and take precedence over
// session variables. Typed values project their field tree through /variables.
export async function resolveCompletionObject(
    lookupDocumentedObject,
    variables,
    receiverPath
) {
    const documented = await lookupDocumentedObject(receiverPath)
    if (documented) return documented

    const [root, ...members] = receiverPath.split('.')
    let attributes = variables?.[root]?.attributes
    for (const name of members) {
        attributes = attributes?.find(
            (attribute) => attribute.name === name
        )?.attributes
    }
    if (!attributes) return null
    return { functions: [], attributes }
}

export function isCompatibleCompletionType(expectedType, actualType) {
    if (!expectedType || expectedType === 'any') return true
    if (expectedType === actualType) return true
    if (expectedType === 'typed.contract') {
        return [
            'typed.type',
            'typed.struct',
            'typed.list',
            'typed.dict',
            'typed.optional',
        ].includes(actualType)
    }
    return false
}
