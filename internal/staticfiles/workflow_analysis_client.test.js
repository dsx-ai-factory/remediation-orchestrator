// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { describe, expect, jest, test } from '@jest/globals'
import {
    assertWorkflowAnalysisHasEvents,
    buildWorkflowAnalysisDebugURL,
    parseUploadedWorkflowAnalysis,
    readWorkflowAnalysisResponse,
    validateWorkflowAnalysis,
    WorkflowAnalysisEventsError,
} from './workflow_analysis_client.js'

function responseWithText({ ok, status, text }) {
    return {
        ok,
        status,
        text: jest.fn(function readText() {
            return Promise.resolve(text)
        }),
    }
}

describe('workflow analysis debug URL', function workflowAnalysisDebugURLTests() {
    test('omits optional parameters', function omitsOptionalParameters() {
        expect(buildWorkflowAnalysisDebugURL('workflow/id')).toBe(
            '/api/v1/script/debug?workflow_id=workflow%2Fid'
        )
    })

    test('encodes identifiers and includes test mode', function encodesURL() {
        expect(
            buildWorkflowAnalysisDebugURL(
                'cluster/workflow: 1',
                'run id/+',
                true
            )
        ).toBe(
            '/api/v1/script/debug?workflow_id=cluster%2Fworkflow%3A%201&run_id=run%20id%2F%2B&test=true'
        )
    })

    test('requires a workflow ID', function requiresWorkflowID() {
        expect(function buildWithoutWorkflowID() {
            return buildWorkflowAnalysisDebugURL('')
        }).toThrow('workflowID is required.')
    })
})

describe('workflow analysis response', function workflowAnalysisResponseTests() {
    test('reads and parses a successful response once', async function readsSuccess() {
        const response = responseWithText({
            ok: true,
            status: 200,
            text: '{"events":[],"future_field":"kept"}',
        })

        await expect(readWorkflowAnalysisResponse(response)).resolves.toEqual({
            events: [],
            future_field: 'kept',
        })
        expect(response.text).toHaveBeenCalledTimes(1)
    })

    test('uses a JSON error before response text', async function usesJSONError() {
        const response = responseWithText({
            ok: false,
            status: 500,
            text: '{"error":"analysis replay failed","detail":"ignored"}',
        })

        await expect(readWorkflowAnalysisResponse(response)).rejects.toThrow(
            'analysis replay failed'
        )
        expect(response.text).toHaveBeenCalledTimes(1)
    })

    test('uses nonempty response text when no JSON error exists', async function usesTextError() {
        const response = responseWithText({
            ok: false,
            status: 502,
            text: '  upstream unavailable  ',
        })

        await expect(readWorkflowAnalysisResponse(response)).rejects.toThrow(
            'upstream unavailable'
        )
        expect(response.text).toHaveBeenCalledTimes(1)
    })

    test('uses status when the response text is empty', async function usesStatusError() {
        const response = responseWithText({
            ok: false,
            status: 503,
            text: '   ',
        })

        await expect(readWorkflowAnalysisResponse(response)).rejects.toThrow(
            'Workflow analysis request failed with status 503.'
        )
        expect(response.text).toHaveBeenCalledTimes(1)
    })

    test('rejects invalid JSON from a successful response', async function rejectsInvalidJSON() {
        const response = responseWithText({
            ok: true,
            status: 200,
            text: 'not-json',
        })

        await expect(readWorkflowAnalysisResponse(response)).rejects.toThrow(
            'Workflow analysis response is not valid JSON.'
        )
        expect(response.text).toHaveBeenCalledTimes(1)
    })
})

describe('workflow analysis validation', function workflowAnalysisValidationTests() {
    test('allows an empty events array at the structural boundary', function allowsEmptyEvents() {
        const analysis = { events: [] }
        expect(validateWorkflowAnalysis(analysis)).toBe(analysis)
    })

    test.each([null, [], 'analysis'])(
        'rejects a non-object value %#p',
        function rejectsNonObject(value) {
            expect(function validateValue() {
                return validateWorkflowAnalysis(value)
            }).toThrow('Workflow analysis must be a JSON object.')
        }
    )

    test('rejects an object without an events array', function rejectsMissingEvents() {
        try {
            validateWorkflowAnalysis({ events: {} })
            throw new Error('Expected validation to fail.')
        } catch (error) {
            expect(error).toBeInstanceOf(WorkflowAnalysisEventsError)
            expect(error).toHaveProperty(
                'message',
                'Workflow analysis must contain an events array.'
            )
        }
    })

    test('applies the nonempty events policy separately', function rejectsEmptyEvents() {
        try {
            assertWorkflowAnalysisHasEvents({ events: [] })
            throw new Error('Expected validation to fail.')
        } catch (error) {
            expect(error).toBeInstanceOf(WorkflowAnalysisEventsError)
            expect(error).toHaveProperty(
                'message',
                'The workflow analysis has no events.'
            )
        }

        const analysis = { events: [{ sequence_id: 1 }] }
        expect(assertWorkflowAnalysisHasEvents(analysis)).toBe(analysis)
    })

    test('parses uploaded JSON through validation and preserves unknown fields', function parsesUpload() {
        const analysis = parseUploadedWorkflowAnalysis(
            '{"events":[],"future_field":{"enabled":true}}'
        )

        expect(analysis).toEqual({
            events: [],
            future_field: { enabled: true },
        })
    })

    test('rejects uploaded JSON without an events array', function rejectsInvalidUploadShape() {
        expect(function parseInvalidUpload() {
            return parseUploadedWorkflowAnalysis('{"workflow_id":"workflow"}')
        }).toThrow('Workflow analysis must contain an events array.')
    })
})
