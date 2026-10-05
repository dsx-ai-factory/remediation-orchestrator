// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
