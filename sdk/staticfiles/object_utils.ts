// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Pure helper functions related to Object handling.

/**
 * Returns the value of a given object at the provided key or the provided default
 * value if the object is null or undefined, the key doesn't exist or if the value
 * of the key is undefined or null.
 * @param obj The input object
 * @param key The key to query
 * @param defaultValue The value to return if the key is not found
 * @returns The found value or the default value
 */
export function get(
    obj: any | null | undefined,
    key: string,
    defaultValue: unknown
): unknown {
    if (obj === null || obj === undefined) {
        return defaultValue
    }

    if (obj.constructor !== Object) {
        return defaultValue
    }

    const result = obj[key]
    if (result === undefined || result === null) {
        return defaultValue
    }

    return result
}
