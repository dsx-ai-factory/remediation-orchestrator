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
 * Pure adapters from Metric Explorer wire types to local chart input
 * shapes (ScatterDataset / LineDataset / BarDataset / BoxInput in
 * components/charts/chart-types). No side effects on import. This is
 * the boundary where domain field names become chart-ready point pairs.
 */

import type {
    ScatterDataset,
    LineDataset,
    BarDataset,
    BoxInput,
} from '../components/charts/chart-types'
import { formatBound } from '../components/charts/chart-utils'
import type {
    ScatterPoint,
    TrendBucket,
    HistBucket,
    BoxBucket,
} from './metric-trend-types'

export function groupByHostname(points: ScatterPoint[]): ScatterDataset[] {
    const groups = new Map<string, { x: number; y: number }[]>()
    for (const pt of points) {
        const key = pt.hostname ?? '(aggregate)'
        const arr = groups.get(key) ?? []
        arr.push({ x: new Date(pt.timestamp).getTime(), y: pt.value })
        groups.set(key, arr)
    }
    return Array.from(groups.entries()).map(function toDataset([label, data]) {
        return { label, data }
    })
}

export function toTrendDatasets(buckets: TrendBucket[]): LineDataset[] {
    return [
        {
            label: 'Median',
            data: buckets.map(function toMedianPoint(b) {
                return { x: new Date(b.bucket), y: b.median }
            }),
        },
        {
            label: 'P90',
            data: buckets.map(function toP90Point(b) {
                return { x: new Date(b.bucket), y: b.p90 }
            }),
        },
        {
            label: 'Max',
            data: buckets.map(function toMaxPoint(b) {
                return { x: new Date(b.bucket), y: b.max }
            }),
        },
    ]
}

export function toDistDatasets(
    buckets: HistBucket[],
    unit: string
): BarDataset[] {
    return [
        {
            label: unit || 'Count',
            data: buckets.map(function toBucket(b) {
                return {
                    x: `${formatBound(b.low)}–${formatBound(b.high)}`,
                    y: b.count,
                }
            }),
        },
    ]
}

export function toBoxInputs(buckets: BoxBucket[]): BoxInput[] {
    return buckets.map((b) => {
        return {
            label: b.bucket,
            min: b.w_min,
            q1: b.q1,
            median: b.median,
            q3: b.q3,
            max: b.w_max,
            items: b.items ?? undefined,
            outliers: b.outliers ?? undefined,
        }
    })
}
