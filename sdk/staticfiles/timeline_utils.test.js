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
    collectTimelineErrorTargets,
    filterTimelineTree,
    findItemBySequenceID,
    formatWorkflowDuration,
    getPatternHandlerContext,
    getWorkflowBadgeStatus,
    getWorkflowTimeRange,
    isTimelineErrorItem,
    isWorkflowRunning,
    isWorkflowAnalysisEventError,
    normalizeWorkflowStatus,
} from './timeline_utils.js'

describe('workflow summary', () => {
    test.each([
        [42_000, '42s'],
        [24 * 60_000 + 11_000, '24m 11s'],
        [2 * 3_600_000 + 3 * 60_000 + 4_000, '2h 3m 4s'],
        [24 * 3_600_000 + 2 * 3_600_000 + 3 * 60_000, '1d 2h 3m'],
    ])('formats %i milliseconds', (duration, expected) => {
        expect(formatWorkflowDuration(duration)).toBe(expected)
    })

    test('uses workflow timestamps for a completed workflow', () => {
        expect(
            getWorkflowTimeRange(
                [
                    {
                        timing: { timestamp: '2026-01-01T00:01:00Z' },
                    },
                ],
                '2026-01-01T00:00:00Z',
                '2026-01-01T00:02:00Z',
                Date.parse('2026-01-01T00:03:00Z')
            )
        ).toEqual({
            start: Date.parse('2026-01-01T00:00:00Z'),
            end: Date.parse('2026-01-01T00:02:00Z'),
        })
    })

    test('uses the current time for a running workflow', () => {
        const currentTime = Date.parse('2026-01-01T00:03:00Z')
        expect(
            getWorkflowTimeRange(
                [
                    {
                        details: { timestamp: '2026-01-01T00:01:00Z' },
                    },
                ],
                null,
                null,
                currentTime
            )
        ).toEqual({
            start: Date.parse('2026-01-01T00:01:00Z'),
            end: currentTime,
        })
    })

    test.each([
        [null, true],
        ['', true],
        ['invalid', true],
        ['1969-12-31T23:59:59Z', true],
        ['2026-01-01T00:02:00Z', false],
    ])('identifies running workflow end time %s', (endTime, expected) => {
        expect(isWorkflowRunning(endTime)).toBe(expected)
    })

    test.each([
        ['WORKFLOW_EXECUTION_STATUS_RUNNING', 'running'],
        ['COMPLETED', 'finished'],
        ['FAILED', 'failed'],
        ['CANCELED', 'ignored'],
        ['UNSPECIFIED', 'unknown'],
    ])('maps %s to the %s badge', (status, expected) => {
        expect(getWorkflowBadgeStatus(status)).toBe(expected)
    })

    test.each([
        ['WORKFLOW_EXECUTION_STATUS_RUNNING', 'RUNNING'],
        ['COMPLETED', 'COMPLETED'],
        ['', ''],
        [null, ''],
    ])('normalizes workflow status %s to %s', (status, expected) => {
        expect(normalizeWorkflowStatus(status)).toBe(expected)
    })
})

describe('raw event timeline selection', () => {
    const functionItem = {
        id: 'function-4',
        startEvent: { sequence_id: 4 },
        endEvent: { sequence_id: 9 },
        children: [],
    }
    const activityItem = {
        id: 'activity-10',
        startEvent: { sequence_id: 10 },
        endEvent: { sequence_id: 15 },
        children: [],
    }
    const tree = [{ id: 'parent', children: [functionItem, activityItem] }]

    test.each([
        [4, functionItem],
        [9, functionItem],
        [10, activityItem],
        [15, activityItem],
    ])('finds raw event %i on its timeline item', (sequenceID, item) => {
        expect(findItemBySequenceID(tree, sequenceID)).toEqual({
            item,
            parents: ['parent'],
        })
    })

    test('does not find an unrelated raw event', () => {
        expect(findItemBySequenceID(tree, 99)).toBeNull()
    })
})

describe('getPatternHandlerContext', () => {
    test('extracts a patterns.sequence state from its generated handler', () => {
        const item = {
            type: 'Function',
            name: 'handler',
            args: [
                {
                    scenario: 'triage',
                    id: '84e342a35669ade1',
                    value: { type: 'string', value: 'wait_for_review' },
                    metadata: [
                        {
                            key: { type: 'string', value: 'ticket' },
                            value: { type: 'string', value: 'CASE-31483' },
                        },
                    ],
                },
            ],
        }

        expect(getPatternHandlerContext(item)).toEqual({
            scenario: 'triage',
            state: 'wait_for_review',
            id: '84e342a35669ade1',
            metadata: {
                ticket: 'CASE-31483',
            },
        })
    })

    test('supports empty metadata and primitive state values', () => {
        const item = {
            type: 'FunctionEnded',
            name: 'handler',
            args: [
                {
                    scenario: 'screen',
                    value: { type: 'bool', value: true },
                    metadata: [],
                },
            ],
        }

        expect(getPatternHandlerContext(item)).toEqual({
            scenario: 'screen',
            state: true,
            id: undefined,
            metadata: {},
        })
    })

    test('does not reformat ordinary functions named handler', () => {
        expect(
            getPatternHandlerContext({
                type: 'Function',
                name: 'handler',
                args: [{ request: 'value' }],
            })
        ).toBeNull()
    })
})

describe('timeline error navigation', () => {
    test.each([
        [{ type: 'ActivityFailed' }, true],
        [{ type: 'FunctionError' }, true],
        [{ type: 'ChildWorkflowFailed' }, true],
        [{ type: 'OnFailureHandlerStarted' }, true],
        [{ type: 'Activity', error: { message: 'failed' } }, true],
        [
            {
                type: 'FunctionEnded',
                endEvent: {
                    timing: {
                        failure_details: { message: 'failed' },
                    },
                },
            },
            true,
        ],
        [{ type: 'ActivityIncomplete' }, false],
        [{ type: 'FunctionEnded', error: '' }, false],
    ])('classifies supported error shapes', (item, expected) => {
        expect(isTimelineErrorItem(item)).toBe(expected)
    })

    test.each([
        [{ type: 'ActivityFail' }, true],
        [{ type: 'FunctionError' }, true],
        [{ type: 'ChildWorkflowFail' }, true],
        [{ type: 'OnFailureHandlerStarted' }, true],
        [{ type: 'ActivityComplete', details: { error: 'failed' } }, true],
        [
            {
                type: 'FunctionReturn',
                timing: { failure_details: { message: 'failed' } },
            },
            true,
        ],
        [{ type: 'ActivityComplete', details: {} }, false],
    ])('classifies raw workflow analysis error events', (event, expected) => {
        expect(isWorkflowAnalysisEventError(event)).toBe(expected)
    })

    test('collects parent paths and sorts errors by rendered row number', () => {
        const lastRow = {
            id: 'last-row',
            type: 'OnFailureHandlerStarted',
            originalIndex: 10,
            startTime: 100,
            endTime: 900,
            startEvent: { sequence_id: 40 },
            children: [],
        }
        const secondRow = {
            id: 'second-row',
            type: 'ActivityFailed',
            originalIndex: 6,
            startTime: 100,
            endTime: 400,
            endEvent: { sequence_id: 22 },
            children: [],
        }
        const firstRow = {
            id: 'first-row',
            type: 'FunctionError',
            originalIndex: 3,
            startTime: 50,
            endTime: 200,
            endEvent: { sequence_id: 21 },
            children: [],
        }
        const tree = [
            {
                id: 'root',
                type: 'Function',
                children: [
                    secondRow,
                    {
                        id: 'group',
                        type: 'FunctionGroup',
                        children: [firstRow],
                    },
                ],
            },
            lastRow,
        ]

        const targets = collectTimelineErrorTargets(tree)

        expect(
            targets.map(({ itemId, parentIds }) => {
                return { itemId, parentIds }
            })
        ).toEqual([
            {
                itemId: 'first-row',
                parentIds: ['root', 'group'],
            },
            {
                itemId: 'second-row',
                parentIds: ['root'],
            },
            {
                itemId: 'last-row',
                parentIds: [],
            },
        ])
    })

    test('counts only errors retained by active filters', () => {
        const tree = [
            {
                id: 'root',
                name: 'triage',
                type: 'Function',
                children: [
                    {
                        id: 'activity-error',
                        name: 'check_operation_done',
                        type: 'ActivityFailed',
                        activityType: 'gcp/check_operation_done',
                        startTime: 10,
                        endTime: 20,
                        children: [],
                    },
                    {
                        id: 'function-error',
                        name: 'repair_faulty_host',
                        type: 'FunctionError',
                        startTime: 30,
                        endTime: 40,
                        children: [],
                    },
                ],
            },
        ]

        const filteredTree = filterTimelineTree(
            tree,
            'check_operation_done',
            'ActivityFailed'
        )

        expect(collectTimelineErrorTargets(tree)).toHaveLength(2)
        expect(collectTimelineErrorTargets(filteredTree)).toHaveLength(1)
        expect(filteredTree[0].children[0].id).toBe('activity-error')
    })
})
