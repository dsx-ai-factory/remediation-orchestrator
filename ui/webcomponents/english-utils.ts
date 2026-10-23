// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

export function pluralize(str: string, count: number): string {
    if (!str || count === 1) {
        return str
    }

    const lower = str.toLowerCase()

    if (
        lower.endsWith('s') ||
        lower.endsWith('x') ||
        lower.endsWith('z') ||
        lower.endsWith('ch') ||
        lower.endsWith('sh')
    ) {
        return `${str}es`
    }

    if (lower.endsWith('y')) {
        const secondToLast = lower.charAt(lower.length - 2)
        if (!'aeiou'.includes(secondToLast)) {
            return `${str.slice(0, -1)}ies`
        }
    }

    return `${str}s`
}
