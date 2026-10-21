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
 * Shape of the metric_trend endpoint's JSON response. Fields are snake_case
 * to match the API; rename at the API boundary if that contract changes.
 *
 * Consumers translate these into Chart.js dataset shapes via
 * metric-trend-adapters.ts; the React chart components under
 * components/charts/ never see these types.
 */

export type ScatterPoint = {
    hostname: string | null
    run_id: string | null
    timestamp: string
    value: number
    is_outlier: boolean
}

export type TrendBucket = {
    bucket: string
    median: number
    p90: number
    max: number
}

export type HistBucket = {
    low: number
    high: number
    count: number
}

export type BoxBucket = {
    bucket: string
    w_min: number
    q1: number
    median: number
    q3: number
    w_max: number
    outliers: number[] | null
    items: number[] | null
}

export type MetricTrendChartData = {
    unit: string
    scatter_points: ScatterPoint[] | null
    trend_buckets: TrendBucket[] | null
    hist_buckets: HistBucket[] | null
    box_buckets: BoxBucket[] | null
}
