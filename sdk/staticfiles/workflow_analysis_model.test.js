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
    buildSourceCatalog,
    buildWorkflowAnalysisRunURL,
    findAdjacentNodeHistoryEventIndex,
    findEventIndexBySequenceID,
    findNodeHistoryMarkers,
    findWorkflowRegistrationSourceLocation,
    parseSourcePosition,
    resolveEventSourceLocation,
} from './workflow_analysis_model.js'

describe('workflow analysis source catalog', () => {
    test('collects the root and pinned dependency scripts', () => {
        const sources = buildSourceCatalog({
            script_id: 'root-id',
            script_name: 'root.star',
            script_body: 'load("helpers.star", "helper")',
            events: [
                {
                    type: 'ActivityComplete',
                    details: {
                        activityType: 'scriptserver/resolve_dependency_scripts',
                        result: {
                            DependencyScripts: {
                                'helpers.star': {
                                    id: 'helper-id',
                                    name: 'helpers.star',
                                    contents: 'def helper():\n    pass',
                                    contents_sha256: 'hash',
                                },
                            },
                        },
                    },
                },
            ],
        })

        expect([...sources.keys()]).toEqual(['root.star', 'helpers.star'])
        expect(sources.get('root.star').role).toBe('root')
        expect(sources.get('helpers.star')).toMatchObject({
            id: 'helper-id',
            role: 'dependency',
            contentsSHA256: 'hash',
        })
    })

    test('supports legacy data with only a script-selection activity', () => {
        const sources = buildSourceCatalog({
            events: [
                {
                    type: 'ActivityComplete',
                    details: {
                        activityType: 'scriptserver/get-script',
                        result: {
                            Script: {
                                id: 'root-id',
                                name: 'legacy.star',
                                contents: 'def main():\n    pass',
                            },
                        },
                    },
                },
            ],
        })

        expect([...sources.keys()]).toEqual(['legacy.star'])
    })
})

describe('workflow analysis source selection', () => {
    const events = [
        {
            sequence_id: 3,
            type: 'FunctionCall',
            details: { position: 'root.star:8:3' },
        },
        {
            sequence_id: 4,
            type: 'FunctionCall',
            details: { position: 'helpers.star:12:7' },
        },
        {
            sequence_id: 5,
            type: 'ActivityStart',
            details: {},
        },
        {
            sequence_id: 6,
            type: 'FunctionReturn',
            details: { functionCallSequenceID: 4 },
        },
    ]

    test('parses file names that contain colons', () => {
        expect(parseSourcePosition('folder:name.star:12:7')).toEqual({
            filename: 'folder:name.star',
            line: 12,
            column: 7,
        })
    })

    test('uses the most recent function location for activity events', () => {
        expect(resolveEventSourceLocation(events, 2)).toEqual({
            filename: 'helpers.star',
            line: 12,
            column: 7,
        })
    })

    test('uses the most recent function location when an event position is malformed', () => {
        const malformedEvents = events.map((event, index) => {
            if (index !== 2) return event
            return {
                ...event,
                details: { position: 'malformed-position' },
            }
        })

        expect(resolveEventSourceLocation(malformedEvents, 2)).toEqual({
            filename: 'helpers.star',
            line: 12,
            column: 7,
        })
    })

    test('uses the workflow registration before the first function call', () => {
        const initialSourceLocation = {
            filename: 'root.star',
            line: 16,
            column: 1,
        }

        expect(
            resolveEventSourceLocation(
                [{ type: 'ActivityStart', details: {} }],
                0,
                initialSourceLocation
            )
        ).toEqual(initialSourceLocation)
    })

    test('uses the workflow registration when the first position is malformed', () => {
        const initialSourceLocation = {
            filename: 'root.star',
            line: 16,
            column: 1,
        }

        expect(
            resolveEventSourceLocation(
                [
                    {
                        type: 'ActivityStart',
                        details: { position: 'malformed-position' },
                    },
                ],
                0,
                initialSourceLocation
            )
        ).toEqual(initialSourceLocation)
    })

    test('uses the linked call location for return events', () => {
        expect(resolveEventSourceLocation(events, 3)).toEqual({
            filename: 'helpers.star',
            line: 12,
            column: 7,
        })
    })

    test('finds raw events by sequence ID', () => {
        expect(findEventIndexBySequenceID(events, 5)).toBe(2)
        expect(findEventIndexBySequenceID(events, 99)).toBe(-1)
    })
})

describe('workflow analysis node history markers', () => {
    test('maps successful history records to their exact activity start', () => {
        const events = [
            {
                sequence_id: 10,
                type: 'ActivityStart',
                details: {
                    activityType: 'history/record',
                    args: [
                        {
                            ClusterID: 'cluster-a',
                            EventType: 'DIAGNOSED',
                            Hostname: 'node-a',
                            OccurredAt: '2026-08-26T12:00:00Z',
                            RunID: 'run-a',
                            Tags: { reason: 'test' },
                            WorkflowID: 'workflow-a',
                        },
                    ],
                },
            },
            {
                sequence_id: 11,
                type: 'ActivityComplete',
                details: { activityStartSequenceID: 10 },
            },
        ]

        expect(findNodeHistoryMarkers(events)).toEqual([
            {
                clusterID: 'cluster-a',
                eventIndex: 0,
                eventType: 'DIAGNOSED',
                hostname: 'node-a',
                occurredAt: '2026-08-26T12:00:00Z',
                runID: 'run-a',
                sequenceID: 10,
                tags: { reason: 'test' },
                workflowID: 'workflow-a',
            },
        ])
    })

    test('excludes failed and unrelated record activities', () => {
        const events = [
            {
                sequence_id: 20,
                type: 'ActivityStart',
                details: {
                    activityType: 'history/record',
                    args: [
                        {
                            event_type: 'REPAIR',
                            hostname: 'node-b',
                            run_id: 'run-b',
                            workflow_id: 'workflow-b',
                        },
                    ],
                },
            },
            {
                sequence_id: 21,
                type: 'ActivityFail',
                details: { activityStartSequenceID: 20 },
            },
            {
                sequence_id: 22,
                type: 'ActivityStart',
                details: {
                    activityType: 'other/record',
                    args: [{ event_type: 'VALIDATION' }],
                },
            },
            {
                sequence_id: 23,
                type: 'ActivityComplete',
                details: { activityStartSequenceID: 22 },
            },
        ]

        expect(findNodeHistoryMarkers(events)).toEqual([])
    })

    test('finds the adjacent node history event in either direction', () => {
        const markers = [
            { eventIndex: 2 },
            { eventIndex: 7 },
            { eventIndex: 11 },
        ]

        expect(findAdjacentNodeHistoryEventIndex(markers, 7, -1)).toBe(2)
        expect(findAdjacentNodeHistoryEventIndex(markers, 7, 1)).toBe(11)
        expect(findAdjacentNodeHistoryEventIndex(markers, 2, -1)).toBe(-1)
        expect(findAdjacentNodeHistoryEventIndex(markers, 11, 1)).toBe(-1)
    })
})

describe('workflow analysis run navigation', () => {
    test('replaces the run and preserves tenant query parameters', () => {
        expect(
            buildWorkflowAnalysisRunURL(
                '?workflow_id=workflow-a&run_id=current-run&tenant=tenant-a',
                'workflow-a',
                'previous-run'
            )
        ).toBe(
            '/script/analysis?workflow_id=workflow-a&run_id=previous-run&tenant=tenant-a'
        )
    })
})

describe('workflow analysis registration source', () => {
    test('finds the registration for the selected workflow', () => {
        const sources = new Map([
            [
                'root.star',
                {
                    name: 'root.star',
                    role: 'root',
                    contents:
                        'register_workflow(other)\n\n  register_workflow(main)',
                },
            ],
        ])

        expect(findWorkflowRegistrationSourceLocation(sources, 'main')).toEqual(
            {
                filename: 'root.star',
                line: 3,
                column: 3,
            }
        )
    })

    test('uses the first registration when the workflow name is unavailable', () => {
        const sources = new Map([
            [
                'root.star',
                {
                    name: 'root.star',
                    role: 'root',
                    contents:
                        '# register_workflow(commented)\nregister_workflow(main)',
                },
            ],
        ])

        expect(findWorkflowRegistrationSourceLocation(sources)).toEqual({
            filename: 'root.star',
            line: 2,
            column: 1,
        })
    })
})
