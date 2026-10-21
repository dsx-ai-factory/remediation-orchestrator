// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Side-effect: registers a native-Date Chart.js time-axis adapter on the global
 * Chart.js instance. Import once before any time-scale chart constructs.
 */
import { _adapters } from 'chart.js'

_adapters._date.override({
    formats: () => ({}) as Record<string, string>,
    parse: (value: string | number | Date) => {
        if (value instanceof Date) return value.getTime()
        if (typeof value === 'number') return value
        return new Date(value).getTime()
    },
    format: (timestamp: number) => new Date(timestamp).toLocaleString(),
    add: (timestamp: number, amount: number, unit: string) => {
        const date = new Date(timestamp)
        switch (unit) {
            case 'millisecond':
                return date.setMilliseconds(date.getMilliseconds() + amount)
            case 'second':
                return date.setSeconds(date.getSeconds() + amount)
            case 'minute':
                return date.setMinutes(date.getMinutes() + amount)
            case 'hour':
                return date.setHours(date.getHours() + amount)
            case 'day':
                return date.setDate(date.getDate() + amount)
            case 'week':
                return date.setDate(date.getDate() + amount * 7)
            case 'month':
                return date.setMonth(date.getMonth() + amount)
            case 'year':
                return date.setFullYear(date.getFullYear() + amount)
            default:
                return timestamp + amount
        }
    },
    diff: (max: number, min: number, unit: string) => {
        const diff = max - min
        switch (unit) {
            case 'millisecond':
                return diff
            case 'second':
                return diff / 1000
            case 'minute':
                return diff / 60000
            case 'hour':
                return diff / 3600000
            case 'day':
                return diff / 86400000
            case 'week':
                return diff / 604800000
            case 'month':
                return diff / 2628000000
            case 'year':
                return diff / 31536000000
            default:
                return diff
        }
    },
    startOf: (timestamp: number, unit: string) => {
        const date = new Date(timestamp)
        switch (unit) {
            case 'second':
                date.setMilliseconds(0)
                break
            case 'minute':
                date.setSeconds(0, 0)
                break
            case 'hour':
                date.setMinutes(0, 0, 0)
                break
            case 'day':
                date.setHours(0, 0, 0, 0)
                break
            case 'week':
                date.setHours(0, 0, 0, 0)
                date.setDate(date.getDate() - date.getDay())
                break
            case 'month':
                date.setDate(1)
                date.setHours(0, 0, 0, 0)
                break
            case 'year':
                date.setMonth(0, 1)
                date.setHours(0, 0, 0, 0)
                break
        }
        return date.getTime()
    },
    endOf: (timestamp: number, unit: string) => {
        const date = new Date(timestamp)
        switch (unit) {
            case 'second':
                date.setMilliseconds(999)
                break
            case 'minute':
                date.setSeconds(59, 999)
                break
            case 'hour':
                date.setMinutes(59, 59, 999)
                break
            case 'day':
                date.setHours(23, 59, 59, 999)
                break
            case 'week':
                date.setHours(23, 59, 59, 999)
                date.setDate(date.getDate() + (6 - date.getDay()))
                break
            case 'month':
                date.setMonth(date.getMonth() + 1, 0)
                date.setHours(23, 59, 59, 999)
                break
            case 'year':
                date.setMonth(11, 31)
                date.setHours(23, 59, 59, 999)
                break
        }
        return date.getTime()
    },
})
