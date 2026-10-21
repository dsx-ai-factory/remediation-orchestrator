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
    aggPairKey,
    aggregatesToForestPlotGroups,
    formatCell,
    groupAggregatesByTestMetric,
    metricRowKey,
    pairKey,
    pairLabel,
    parseConfigParams,
    serializeConfigParams,
    type ConfigPair,
    type MetricAggregate,
} from './compare-config.js'

function makeAgg(over: Partial<MetricAggregate>): MetricAggregate {
    return {
        test_name: 'nccl',
        metric_name: 'busbw',
        hardware_config: 'gb200',
        software_config: 'fw-1.0',
        mean: 100,
        stddev: 5,
        sample_count: 10,
        ...over,
    }
}

describe('parseConfigParams', () => {
    test('parses repeated config params into pairs', () => {
        expect(
            parseConfigParams('?config=gb200:fw-1.0&config=gh200:fw-2.0')
        ).toEqual([
            { hwConfig: 'gb200', swConfig: 'fw-1.0' },
            { hwConfig: 'gh200', swConfig: 'fw-2.0' },
        ])
    })

    test('tolerates a missing leading question mark', () => {
        expect(parseConfigParams('config=gb200:fw-1.0')).toEqual([
            { hwConfig: 'gb200', swConfig: 'fw-1.0' },
        ])
    })

    test('rejects a value with an internal colon (not in the tag charset)', () => {
        // Tag values cannot contain a colon, which is what makes the single-colon
        // separator unambiguous; a second colon means the value is invalid.
        expect(parseConfigParams('config=gb200:fw:1.0')).toEqual([])
    })

    test('drops malformed params (no colon, empty side)', () => {
        expect(
            parseConfigParams(
                'config=gb200&config=:fw&config=gb200:&config=gb200:fw'
            )
        ).toEqual([{ hwConfig: 'gb200', swConfig: 'fw' }])
    })

    test('drops values outside the tag charset', () => {
        expect(
            parseConfigParams(
                'config=gb200 x:fw&config=gb%3A200:fw&config=gb200:fw'
            )
        ).toEqual([{ hwConfig: 'gb200', swConfig: 'fw' }])
    })

    test('dedupes repeated identical pairs (avoids duplicate column keys)', () => {
        expect(
            parseConfigParams(
                '?config=gb200:fw-1.0&config=gb200:fw-1.0&config=gh200:fw-2.0'
            )
        ).toEqual([
            { hwConfig: 'gb200', swConfig: 'fw-1.0' },
            { hwConfig: 'gh200', swConfig: 'fw-2.0' },
        ])
    })

    test('empty search yields no pairs', () => {
        expect(parseConfigParams('')).toEqual([])
    })
})

describe('serializeConfigParams', () => {
    test('round-trips to repeated config params with literal colons', () => {
        expect(
            serializeConfigParams([
                { hwConfig: 'gb200', swConfig: 'fw-1.0' },
                { hwConfig: 'gh200', swConfig: 'fw-2.0' },
            ])
        ).toBe('config=gb200:fw-1.0&config=gh200:fw-2.0')
    })

    test('empty selection serializes to an empty string', () => {
        expect(serializeConfigParams([])).toBe('')
    })
})

describe('pairKey and pairLabel', () => {
    test('pairKey joins hw and sw with a colon', () => {
        expect(pairKey({ hwConfig: 'gb200', swConfig: 'fw-1.0' })).toBe(
            'gb200:fw-1.0'
        )
    })

    test('pairLabel renders hw / sw', () => {
        expect(pairLabel({ hwConfig: 'gb200', swConfig: 'fw-1.0' })).toBe(
            'gb200 / fw-1.0'
        )
    })
})

describe('formatCell', () => {
    const agg: MetricAggregate = {
        test_name: 't',
        metric_name: 'm',
        mean: 12.5,
        stddev: 0.3,
        sample_count: 8,
        unit: 'ms',
    }

    test('formats mean, stddev, unit, and count', () => {
        expect(formatCell(agg)).toBe('12.50 ± 0.30 ms (8)')
    })

    test('omits the unit suffix when unit is absent', () => {
        expect(formatCell({ ...agg, unit: undefined })).toBe('12.50 ± 0.30 (8)')
    })

    test('renders a dash for a missing aggregate', () => {
        expect(formatCell(undefined)).toBe('--')
    })
})

describe('aggPairKey and metricRowKey', () => {
    test('aggPairKey mirrors pairKey for the same hw/sw', () => {
        const agg = makeAgg({
            hardware_config: 'gb200',
            software_config: 'fw-1.0',
        })
        expect(aggPairKey(agg)).toBe(
            pairKey({ hwConfig: 'gb200', swConfig: 'fw-1.0' })
        )
    })

    test('metricRowKey is collision-free for names containing the display delimiter', () => {
        expect(metricRowKey('a / b', 'c')).not.toBe(metricRowKey('a', 'b / c'))
    })
})

describe('groupAggregatesByTestMetric', () => {
    test('groups by (test, metric) with per-pair lookup', () => {
        const rows = groupAggregatesByTestMetric([
            makeAgg({ software_config: 'fw-1.0', mean: 100 }),
            makeAgg({ software_config: 'fw-2.0', mean: 110 }),
        ])
        expect(rows).toHaveLength(1)
        expect(rows[0]?.testName).toBe('nccl')
        expect(rows[0]?.byPair.get('gb200:fw-1.0')?.mean).toBe(100)
        expect(rows[0]?.byPair.get('gb200:fw-2.0')?.mean).toBe(110)
    })

    test('does not merge distinct tuples whose labels would collide', () => {
        const rows = groupAggregatesByTestMetric([
            makeAgg({ test_name: 'a / b', metric_name: 'c' }),
            makeAgg({ test_name: 'a', metric_name: 'b / c' }),
        ])
        expect(rows).toHaveLength(2)
    })

    test('drops aggregates missing a config tag from byPair', () => {
        const rows = groupAggregatesByTestMetric([
            makeAgg({ hardware_config: undefined }),
        ])
        expect(rows[0]?.byPair.size).toBe(0)
    })

    test('rows are sorted by label', () => {
        const rows = groupAggregatesByTestMetric([
            makeAgg({ test_name: 'zeta', metric_name: 'm' }),
            makeAgg({ test_name: 'alpha', metric_name: 'm' }),
        ])
        expect(
            rows.map((row) => `${row.testName} / ${row.metricName}`)
        ).toEqual(['alpha / m', 'zeta / m'])
    })

    test('empty input yields no rows', () => {
        expect(groupAggregatesByTestMetric([])).toEqual([])
    })
})

describe('aggregatesToForestPlotGroups', () => {
    const PAIR_A: ConfigPair = { hwConfig: 'gb200', swConfig: 'fw-1.0' }
    const PAIR_B: ConfigPair = { hwConfig: 'gb200', swConfig: 'fw-2.0' }

    test('one group per metric, rows labelled by test, unit carried', () => {
        const groups = aggregatesToForestPlotGroups(
            [
                makeAgg({
                    software_config: 'fw-1.0',
                    mean: 100,
                    stddev: 5,
                    unit: 'GB/s',
                }),
                makeAgg({
                    software_config: 'fw-2.0',
                    mean: 110,
                    stddev: 4,
                    unit: 'GB/s',
                }),
            ],
            [PAIR_A, PAIR_B]
        )
        expect(groups).toHaveLength(1)
        expect(groups[0]?.metricName).toBe('busbw')
        expect(groups[0]?.unit).toBe('GB/s')
        expect(groups[0]?.rows).toHaveLength(1)
        expect(groups[0]?.rows[0]?.label).toBe('nccl')
        expect(groups[0]?.rows[0]?.points).toEqual([
            { series: 'gb200 / fw-1.0', value: 100, lo: 95, hi: 105 },
            { series: 'gb200 / fw-2.0', value: 110, lo: 106, hi: 114 },
        ])
    })

    test('separates metrics of different scales into their own groups', () => {
        const groups = aggregatesToForestPlotGroups(
            [
                makeAgg({
                    metric_name: 'busbw',
                    mean: 430,
                    stddev: 12,
                    unit: 'GB/s',
                }),
                makeAgg({
                    metric_name: 'latency',
                    mean: 1.24,
                    stddev: 0.11,
                    unit: 'us',
                }),
            ],
            [PAIR_A]
        )
        expect(groups.map((g) => g.metricName)).toEqual(['busbw', 'latency'])
        expect(groups[0]?.unit).toBe('GB/s')
        expect(groups[1]?.unit).toBe('us')
    })

    test('omits pairs with no aggregate for that row', () => {
        const groups = aggregatesToForestPlotGroups(
            [makeAgg({ software_config: 'fw-1.0' })],
            [PAIR_A, PAIR_B]
        )
        expect(groups[0]?.rows[0]?.points).toEqual([
            { series: 'gb200 / fw-1.0', value: 100, lo: 95, hi: 105 },
        ])
    })

    test('stddev of 0 yields lo == hi == mean', () => {
        const groups = aggregatesToForestPlotGroups(
            [makeAgg({ mean: 42, stddev: 0 })],
            [PAIR_A]
        )
        expect(groups[0]?.rows[0]?.points[0]).toEqual({
            series: 'gb200 / fw-1.0',
            value: 42,
            lo: 42,
            hi: 42,
        })
    })

    test('groups are sorted by metric name', () => {
        const groups = aggregatesToForestPlotGroups(
            [
                makeAgg({ test_name: 't', metric_name: 'zeta' }),
                makeAgg({ test_name: 't', metric_name: 'alpha' }),
            ],
            [PAIR_A]
        )
        expect(groups.map((g) => g.metricName)).toEqual(['alpha', 'zeta'])
    })

    test('empty aggregates yield no groups', () => {
        expect(aggregatesToForestPlotGroups([], [PAIR_A])).toEqual([])
    })
})
