// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Pure helpers split out of pct_gauge.tsx so the threshold/segment logic
// stays unit-testable without pulling React/Chart.js into the jest bundle.

export type Threshold = {
    upTo: number
    color: string
}

type Segment = {
    label: string
    color: string
    range: [number, number]
    /** Replaces the default "{label}: {range_size}" hover text. */
    tooltip?: string
}

/**
 * Returns the color for `percentage` from a sorted threshold list. The first
 * threshold whose `upTo` is strictly greater than the value wins; values that
 * exceed every threshold fall back to `fallbackColor`.
 *
 * Standard "high is good" gauges list reds/yellows first and fall back to
 * green. "Low is good" gauges (e.g. nodes-in-automation) list greens/yellows
 * first and fall back to red.
 */
export function colorForPercentage(
    percentage: number,
    thresholds: Threshold[],
    fallbackColor: string
): string {
    for (const t of thresholds) {
        if (percentage < t.upTo) return t.color
    }
    return fallbackColor
}

export type SegmentConfig = {
    filledLabel: string
    remainderLabel: string
    thresholds: Threshold[]
    fallbackColor: string
    remainderColor: string
}

export function segmentsForPercentage(
    percentage: number,
    config: SegmentConfig
): Segment[] {
    return [
        {
            label: config.filledLabel,
            color: colorForPercentage(
                percentage,
                config.thresholds,
                config.fallbackColor
            ),
            range: [0, percentage],
        },
        {
            label: config.remainderLabel,
            color: config.remainderColor,
            range: [percentage, 100],
        },
    ]
}
