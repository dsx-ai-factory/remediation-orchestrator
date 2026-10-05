// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { afterEach, describe, expect, jest, test } from '@jest/globals'
import { buildTimelineTree } from './workflow_timeline_model.js'

const workflowStartTime = '2026-01-01T00:00:00.000Z'
const workflowStartMilliseconds = Date.parse(workflowStartTime)

function timestamp(offsetMilliseconds) {
    return new Date(
        workflowStartMilliseconds + offsetMilliseconds
    ).toISOString()
}

function analysisEvent(sequenceID, type, details, offsetMilliseconds) {
    return {
        sequence_id: sequenceID,
        type,
        details,
        timing: { timestamp: timestamp(offsetMilliseconds) },
    }
}

afterEach(() => {
    jest.useRealTimers()
})

describe('buildTimelineTree', () => {
    test('pairs function returns and errors with their calls', () => {
        const events = [
            analysisEvent(
                11,
                'FunctionCall',
                { functionName: 'returns_value', args: ['input'] },
                100
            ),
            analysisEvent(
                12,
                'FunctionReturn',
                { functionCallSequenceID: 11, result: 'value' },
                1100
            ),
            analysisEvent(
                21,
                'FunctionCall',
                { functionName: 'raises_error' },
                2000
            ),
            analysisEvent(
                22,
                'FunctionError',
                { functionCallSequenceID: 21, error: 'failed' },
                3500
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(5000)
        )

        expect(items).toHaveLength(2)
        expect(items[0]).toMatchObject({
            id: 'function-11',
            type: 'Function',
            name: 'returns_value',
            endEvent: events[1],
            returnValue: 'value',
            duration: 1000,
            originalIndex: 1,
        })
        expect(items[1]).toMatchObject({
            id: 'function-21',
            type: 'FunctionError',
            name: 'raises_error',
            endEvent: events[3],
            error: 'failed',
            duration: 1500,
            originalIndex: 2,
        })
    })

    test('pairs activity outcomes by sequence ID and activity-type fallback', () => {
        const events = [
            analysisEvent(
                31,
                'ActivityStart',
                { activityType: 'module/completes', input: 'first' },
                100
            ),
            analysisEvent(
                32,
                'ActivityComplete',
                {
                    activityStartSequenceID: 31,
                    activityType: 'module/completes',
                    result: 'done',
                },
                1100
            ),
            analysisEvent(
                41,
                'ActivityStart',
                { activityType: 'module/falls_back' },
                2000
            ),
            analysisEvent(
                42,
                'ActivityFail',
                { activityType: 'module/falls_back', error: 'failed' },
                3000
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(4000)
        )

        expect(items).toHaveLength(2)
        expect(items[0]).toMatchObject({
            id: 'activity-31',
            type: 'Activity',
            name: 'completes',
            endEvent: events[1],
            success: true,
            result: 'done',
            duration: 1000,
        })
        expect(items[1]).toMatchObject({
            id: 'activity-41',
            type: 'ActivityFailed',
            name: 'falls_back',
            endEvent: events[3],
            success: false,
            error: 'failed',
            duration: 1000,
        })
    })

    test('pairs completed and failed child workflows with their starts', () => {
        const events = [
            analysisEvent(
                51,
                'ChildWorkflowStart',
                { workflowType: 'CompletedChild' },
                100
            ),
            analysisEvent(
                52,
                'ChildWorkflowComplete',
                {
                    childWorkflowStartSequenceID: 51,
                    workflowId: 'completed-workflow',
                    runId: 'completed-run',
                    result: 'done',
                },
                1100
            ),
            analysisEvent(
                61,
                'ChildWorkflowStart',
                {
                    workflowType: 'FailedChild',
                    workflowId: 'failed-workflow',
                },
                2000
            ),
            analysisEvent(
                62,
                'ChildWorkflowFail',
                {
                    childWorkflowStartSequenceID: 61,
                    runId: 'failed-run',
                    error: 'failed',
                },
                3000
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(4000)
        )

        expect(items).toHaveLength(2)
        expect(items[0]).toMatchObject({
            id: 'child-workflow-51',
            type: 'ChildWorkflow',
            success: true,
            result: 'done',
            duration: 1000,
            childWorkflowLink: {
                workflowID: 'completed-workflow',
                runID: 'completed-run',
            },
        })
        expect(items[1]).toMatchObject({
            id: 'child-workflow-61',
            type: 'ChildWorkflowFailed',
            success: false,
            error: 'failed',
            duration: 1000,
            childWorkflowLink: {
                workflowID: 'failed-workflow',
                runID: 'failed-run',
            },
        })
    })

    test('terminates open functions when the failure handler starts', () => {
        const events = [
            analysisEvent(71, 'FunctionCall', { functionName: 'outer' }, 100),
            analysisEvent(72, 'FunctionCall', { functionName: 'inner' }, 200),
            analysisEvent(
                73,
                'OnFailureHandlerStarted',
                {
                    error: 'terminal error',
                    errorHistory: ['first error'],
                    attempt: 2,
                    bailoutTime: 'bailout timestamp',
                },
                1000
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(2000)
        )

        expect(items).toHaveLength(2)
        expect(items[0]).toMatchObject({
            id: 'function-71',
            type: 'FunctionEnded',
            ended: true,
            incomplete: true,
            endTime: Date.parse(timestamp(2000)),
            duration: 1900,
            children: [
                expect.objectContaining({
                    id: 'function-72',
                    type: 'FunctionError',
                    error: 'terminal error',
                    incomplete: true,
                    endTime: Date.parse(timestamp(2000)),
                    duration: 1800,
                }),
            ],
        })
        expect(items[1]).toMatchObject({
            id: 'failure-73',
            type: 'OnFailureHandlerStarted',
            error: 'terminal error',
            errorHistory: ['first error'],
            attempt: 2,
            bailoutTime: 'bailout timestamp',
            startTime: Date.parse(timestamp(1000)),
            endTime: Date.parse(timestamp(2000)),
            duration: null,
            originalIndex: 3,
        })
    })

    test('marks incomplete items as ongoing for a running workflow', () => {
        jest.useFakeTimers()
        jest.setSystemTime(Date.parse(timestamp(10_000)))
        const events = [
            analysisEvent(
                81,
                'FunctionCall',
                { functionName: 'running' },
                1000
            ),
            analysisEvent(
                82,
                'ActivityStart',
                { activityType: 'module/waiting' },
                2000
            ),
            analysisEvent(
                83,
                'ChildWorkflowStart',
                {
                    workflowType: 'WaitingChild',
                    parentActivitySequenceID: 82,
                },
                3000
            ),
        ]

        const { items } = buildTimelineTree(events, workflowStartTime, null)

        expect(items).toHaveLength(1)
        expect(items[0]).toMatchObject({
            id: 'function-81',
            type: 'FunctionOngoing',
            ongoing: true,
            incomplete: true,
            displayEndTime: null,
            endTime: Date.parse(timestamp(10_000)),
            duration: 9000,
        })
        expect(items[0].children[0]).toMatchObject({
            id: 'activity-82',
            type: 'ActivityIncomplete',
            endTime: Date.parse(timestamp(10_000)),
            duration: 8000,
        })
        expect(items[0].children[0].children[0]).toMatchObject({
            id: 'child-workflow-83',
            type: 'ChildWorkflowIncomplete',
            incomplete: true,
            endTime: Date.parse(timestamp(10_000)),
            duration: 7000,
        })
    })

    test('ends a timestamp-less open function in a closed workflow', () => {
        const events = [
            {
                sequence_id: 84,
                type: 'FunctionCall',
                details: { functionName: 'legacy_function' },
            },
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(10_000)
        )

        expect(items).toEqual([
            expect.objectContaining({
                id: 'function-84',
                type: 'FunctionEnded',
                incomplete: true,
                startTime: null,
                endTime: null,
            }),
        ])
    })

    test('groups consecutive short repeated functions', () => {
        const events = [
            analysisEvent(
                91,
                'FunctionCall',
                { functionName: 'repeated' },
                100
            ),
            analysisEvent(
                92,
                'FunctionReturn',
                { functionCallSequenceID: 91 },
                200
            ),
            analysisEvent(
                93,
                'FunctionCall',
                { functionName: 'repeated' },
                300
            ),
            analysisEvent(
                94,
                'FunctionReturn',
                { functionCallSequenceID: 93 },
                400
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(1000)
        )

        expect(items).toHaveLength(1)
        expect(items[0]).toMatchObject({
            id: 'group-function-91',
            type: 'FunctionGroup',
            name: 'repeated × 2',
            duration: 300,
            collapsed: true,
            originalIndex: 1,
            groupCount: 2,
            groupName: 'repeated',
        })
        expect(items[0].children).toEqual([
            expect.objectContaining({
                id: 'function-91',
                originalIndex: 1,
                duration: 100,
            }),
            expect.objectContaining({
                id: 'function-93',
                originalIndex: 2,
                duration: 100,
            }),
        ])
    })

    test('assigns stable original indexes in item creation order', () => {
        const events = [
            analysisEvent(300, 'FunctionCall', { functionName: 'first' }, 100),
            analysisEvent(
                301,
                'FunctionReturn',
                { functionCallSequenceID: 300 },
                700
            ),
            analysisEvent(
                20,
                'ActivityStart',
                { activityType: 'module/second' },
                800
            ),
            analysisEvent(
                21,
                'ActivityComplete',
                { activityStartSequenceID: 20 },
                1400
            ),
            analysisEvent(
                2,
                'ChildWorkflowStart',
                { workflowType: 'Third' },
                1500
            ),
            analysisEvent(
                3,
                'ChildWorkflowComplete',
                { childWorkflowStartSequenceID: 2 },
                2100
            ),
        ]

        const { items } = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(2500)
        )

        expect(items.map((item) => item.originalIndex)).toEqual([1, 2, 3])
        expect(items.map((item) => item.id)).toEqual([
            'function-300',
            'activity-20',
            'child-workflow-2',
        ])
    })

    test('uses workflow boundaries for the time range', () => {
        const events = [
            analysisEvent(
                101,
                'FunctionCall',
                { functionName: 'bounded' },
                1000
            ),
            analysisEvent(
                102,
                'FunctionReturn',
                { functionCallSequenceID: 101 },
                2000
            ),
        ]

        const result = buildTimelineTree(
            events,
            workflowStartTime,
            timestamp(3000)
        )

        expect(result.timeRange).toEqual({
            start: Date.parse(workflowStartTime),
            end: Date.parse(timestamp(3000)),
        })
    })
})
