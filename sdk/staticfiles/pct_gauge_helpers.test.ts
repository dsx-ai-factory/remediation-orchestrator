// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { describe, expect, test } from '@jest/globals'
import {
    colorForPercentage,
    segmentsForPercentage,
    type Threshold,
} from './pct_gauge_helpers.js'

const RED = '#d6342f'
const YELLOW = '#f4a623'
const GREEN = '#3aa64a'
const GREY = '#e0e0e0'

describe('colorForPercentage', () => {
    test('high-is-good thresholds pick the first matching color', () => {
        const thresholds: Threshold[] = [
            { upTo: 90, color: RED },
            { upTo: 95, color: YELLOW },
        ]
        expect(colorForPercentage(0, thresholds, GREEN)).toBe(RED)
        expect(colorForPercentage(89.999, thresholds, GREEN)).toBe(RED)
        expect(colorForPercentage(90, thresholds, GREEN)).toBe(YELLOW)
        expect(colorForPercentage(94.999, thresholds, GREEN)).toBe(YELLOW)
        expect(colorForPercentage(95, thresholds, GREEN)).toBe(GREEN)
        expect(colorForPercentage(100, thresholds, GREEN)).toBe(GREEN)
    })

    test('low-is-good thresholds (e.g. nodes in automation) work with reversed colors', () => {
        const thresholds: Threshold[] = [
            { upTo: 2, color: GREEN },
            { upTo: 3, color: YELLOW },
        ]
        expect(colorForPercentage(0, thresholds, RED)).toBe(GREEN)
        expect(colorForPercentage(1.999, thresholds, RED)).toBe(GREEN)
        expect(colorForPercentage(2, thresholds, RED)).toBe(YELLOW)
        expect(colorForPercentage(2.999, thresholds, RED)).toBe(YELLOW)
        expect(colorForPercentage(3, thresholds, RED)).toBe(RED)
        expect(colorForPercentage(100, thresholds, RED)).toBe(RED)
    })

    test('empty thresholds always return the fallback', () => {
        expect(colorForPercentage(50, [], GREEN)).toBe(GREEN)
    })
})

describe('segmentsForPercentage', () => {
    const config = {
        filledLabel: 'Healthy',
        remainderLabel: 'Unhealthy',
        thresholds: [
            { upTo: 90, color: RED },
            { upTo: 95, color: YELLOW },
        ],
        fallbackColor: GREEN,
        remainderColor: GREY,
    }

    test('produces filled and remainder segments that sum to 100', () => {
        const segs = segmentsForPercentage(73, config)
        expect(segs).toHaveLength(2)
        expect(segs[0]).toMatchObject({
            label: 'Healthy',
            color: RED,
            range: [0, 73],
        })
        expect(segs[1]).toMatchObject({
            label: 'Unhealthy',
            color: GREY,
            range: [73, 100],
        })
    })

    test('filled segment uses the threshold color for its value', () => {
        expect(segmentsForPercentage(92, config)[0]?.color).toBe(YELLOW)
        expect(segmentsForPercentage(99, config)[0]?.color).toBe(GREEN)
    })

    test('handles edge values 0 and 100', () => {
        expect(segmentsForPercentage(0, config)[0]?.range).toEqual([0, 0])
        expect(segmentsForPercentage(100, config)[1]?.range).toEqual([100, 100])
    })
})
