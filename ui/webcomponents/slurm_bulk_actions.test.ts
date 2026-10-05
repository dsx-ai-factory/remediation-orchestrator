// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { beforeEach, describe, expect, jest, test } from '@jest/globals'
import registerSlurmBulkActions from './slurm_bulk_actions'

type SelectedTableRow = {
    id: string
    secondary: string
}

type ResolveSlurmNodeBulkOperation = (
    operation: string,
    selectedRows: SelectedTableRow[],
    pageConfig: {
        temporalUIBasePath: string
        tableId: string
    }
) => Promise<void>

function jsonResponse(payload: unknown, status = 200): Response {
    const body = JSON.stringify(payload)
    const response = {
        ok: status >= 200 && status < 300,
        status,
        json: async function json() {
            return payload
        },
        text: async function text() {
            return body
        },
        clone: function clone() {
            return response
        },
    }
    return response as Response
}

function maestroFetch(): jest.MockedFunction<typeof window.maestro.fetch> {
    return window.maestro.fetch as jest.MockedFunction<
        typeof window.maestro.fetch
    >
}

function resolveOperation(): ResolveSlurmNodeBulkOperation {
    registerSlurmBulkActions()
    const operation = window.maestro.resolveSlurmNodeBulkOperation
    if (!operation) {
        throw new Error('resolveSlurmNodeBulkOperation was not registered')
    }
    return operation
}

function slurmBulkConfig(): {
    temporalUIBasePath: string
    tableId: string
} {
    return {
        temporalUIBasePath: '/temporal',
        tableId: 'slurm-nodes',
    }
}

beforeEach(() => {
    ;(window as any).maestro = {
        pluralize(value: string, count: number): string {
            return count === 1 ? value : `${value}s`
        },
        fetch: jest.fn(),
        displayError: jest.fn(),
        displayModal: jest.fn(async function displayModal() {
            return { confirmed: false, form: {} }
        }),
        startBulkOperation: jest.fn(async function startBulkOperation() {
            return undefined
        }),
    }
})

describe('resolveSlurmNodeBulkOperation', () => {
    test('resolves selected nodes and starts the confirmed unique cancel workflows', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [
                    {
                        workflow_id: 'wf-a',
                        run_id: 'run-1',
                        node_id: 'node-a',
                        cluster_id: 'cluster-a',
                    },
                    {
                        workflow_id: 'wf-a',
                        run_id: 'run-1',
                        node_id: 'node-a-duplicate',
                        cluster_id: 'cluster-a',
                    },
                    {
                        workflow_id: 'wf-b',
                        run_id: 'run-2',
                        node_id: 'node-b',
                        cluster_id: 'cluster-a',
                    },
                    {
                        workflow_id: 'wf-a',
                        run_id: 'run-3',
                        node_id: 'node-a-retry',
                        cluster_id: 'cluster-a',
                    },
                ],
                nodes_without_workflows: [
                    { node_id: 'node-c', cluster_id: 'cluster-b' },
                ],
                unverified_workflows: [
                    {
                        workflow_id: 'wf-unverified',
                        run_id: 'run-unverified',
                        node_id: 'node-d',
                        cluster_id: 'cluster-c',
                    },
                ],
            })
        )
        jest.mocked(window.maestro.displayModal).mockResolvedValue({
            confirmed: true,
            form: { reason: 'operator action' },
        })

        await resolveOperation()(
            'cancel',
            [
                { id: 'node-a', secondary: 'cluster-a' },
                { id: 'node-c', secondary: 'cluster-b' },
            ],
            slurmBulkConfig()
        )

        expect(maestroFetch()).toHaveBeenCalledWith(
            '/api/v1/slurm/resolve_node_workflows',
            expect.objectContaining({
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    nodes: [
                        { node_id: 'node-a', cluster_id: 'cluster-a' },
                        { node_id: 'node-c', cluster_id: 'cluster-b' },
                    ],
                }),
            })
        )

        const confirmationArgs = jest.mocked(window.maestro.displayModal).mock
            .calls[0][0]
        expect(confirmationArgs.title).toBe('Cancel Workflows')
        expect(confirmationArgs.content).toContain(
            'Found <strong>3</strong> active workflows across 2 selected nodes.'
        )
        expect(confirmationArgs.content).toContain(
            'No workflows found for: cluster-b/node-c'
        )
        expect(confirmationArgs.content).toContain(
            'Active history workflows could not be verified in Temporal for: cluster-c/node-d'
        )

        expect(window.maestro.startBulkOperation).toHaveBeenCalledWith({
            apiPath: '/api/v1/script/bulk_cancel_workflow',
            operation: 'cancel',
            workflows: [
                { workflow_id: 'wf-a', run_id: 'run-1' },
                { workflow_id: 'wf-b', run_id: 'run-2' },
                { workflow_id: 'wf-a', run_id: 'run-3' },
            ],
            reason: 'operator action',
            progressTitle: 'Bulk Cancel',
            failureTitle: 'Failed to start bulk cancel',
            temporalUIBasePath: '/temporal',
            clearSelectionTableId: 'slurm-nodes',
        })
    })

    test('shows the no-active-workflows modal without confirming or starting', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [],
                nodes_without_workflows: [
                    { node_id: 'node-a', cluster_id: 'cluster-a' },
                ],
            })
        )

        await resolveOperation()(
            'restart',
            [{ id: 'node-a', secondary: 'cluster-a' }],
            slurmBulkConfig()
        )

        expect(window.maestro.displayModal).toHaveBeenCalledWith(
            expect.objectContaining({
                title: 'No Active Workflows',
                content: expect.stringContaining(
                    'No workflows found for: cluster-a/node-a.'
                ),
            })
        )
        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('returns after showing the no-active-workflows modal', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [],
                nodes_without_workflows: [
                    { node_id: 'node-a', cluster_id: 'cluster-a' },
                ],
            })
        )
        jest.mocked(window.maestro.displayModal).mockReturnValue(
            new Promise(function neverResolve(resolve) {
                void resolve
            })
        )

        const result = await Promise.race([
            resolveOperation()(
                'restart',
                [{ id: 'node-a', secondary: 'cluster-a' }],
                slurmBulkConfig()
            ).then(function resolved() {
                return 'resolved'
            }),
            new Promise(function pending(resolve) {
                setTimeout(function timeout() {
                    resolve('pending')
                }, 0)
            }),
        ])

        expect(result).toBe('resolved')
        expect(window.maestro.displayModal).toHaveBeenCalledWith(
            expect.objectContaining({ title: 'No Active Workflows' })
        )
        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('shows unverified workflows separately when no workflow can be submitted', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [],
                nodes_without_workflows: [],
                unverified_workflows: [
                    {
                        workflow_id: 'wf-unverified',
                        run_id: 'run-unverified',
                        node_id: 'node-a',
                        cluster_id: 'cluster-a',
                    },
                ],
            })
        )

        await resolveOperation()(
            'restart',
            [{ id: 'node-a', secondary: 'cluster-a' }],
            slurmBulkConfig()
        )

        expect(window.maestro.displayModal).toHaveBeenCalledWith(
            expect.objectContaining({
                title: 'No Verified Workflows',
                content: expect.stringContaining(
                    'Active history workflows could not be verified in Temporal for: cluster-a/node-a.'
                ),
            })
        )
        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('shows all no-submittable workflow statuses', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [],
                nodes_without_workflows: [
                    { node_id: 'node-b', cluster_id: 'cluster-b' },
                ],
                unverified_workflows: [
                    {
                        workflow_id: 'wf-unverified',
                        run_id: 'run-unverified',
                        node_id: 'node-a',
                        cluster_id: 'cluster-a',
                    },
                ],
            })
        )

        await resolveOperation()(
            'restart',
            [
                { id: 'node-a', secondary: 'cluster-a' },
                { id: 'node-b', secondary: 'cluster-b' },
            ],
            slurmBulkConfig()
        )

        const modalArgs = jest.mocked(window.maestro.displayModal).mock
            .calls[0][0]
        expect(modalArgs.title).toBe('No Verified Workflows')
        expect(modalArgs.content).toContain(
            'Active history workflows could not be verified in Temporal for: cluster-a/node-a.'
        )
        expect(modalArgs.content).toContain(
            'No workflows found for: cluster-b/node-b.'
        )
        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('shows resolver errors as workflow-resolution failures', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({ error: 'resolver down' }, 503)
        )

        await resolveOperation()(
            'cancel',
            [{ id: 'node-a', secondary: 'cluster-a' }],
            slurmBulkConfig()
        )

        expect(window.maestro.displayError).toHaveBeenCalledWith({
            title: 'Slurm Bulk Action Error',
            error: expect.any(Error),
        })
        const displayErrorArgs = jest.mocked(window.maestro.displayError).mock
            .calls[0]?.[0]
        expect(displayErrorArgs?.error?.message).toBe('resolver down')
        expect(window.maestro.displayModal).not.toHaveBeenCalled()
        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('does not start workflows when confirmation is cancelled', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [
                    {
                        workflow_id: 'wf-a',
                        run_id: 'run-1',
                        node_id: 'node-a',
                        cluster_id: 'cluster-a',
                    },
                ],
            })
        )
        jest.mocked(window.maestro.displayModal).mockResolvedValue({
            confirmed: false,
            form: {},
        })

        await resolveOperation()(
            'restart',
            [{ id: 'node-a', secondary: 'cluster-a' }],
            slurmBulkConfig()
        )

        expect(window.maestro.startBulkOperation).not.toHaveBeenCalled()
    })

    test('does not report start-operation exceptions as resolver failures', async () => {
        maestroFetch().mockResolvedValue(
            jsonResponse({
                workflows: [
                    {
                        workflow_id: 'wf-a',
                        run_id: 'run-1',
                        node_id: 'node-a',
                        cluster_id: 'cluster-a',
                    },
                ],
            })
        )
        jest.mocked(window.maestro.displayModal).mockResolvedValue({
            confirmed: true,
            form: { reason: 'operator action' },
        })
        jest.mocked(window.maestro.startBulkOperation).mockRejectedValue(
            new Error('unexpected start failure')
        )

        await expect(
            resolveOperation()(
                'cancel',
                [{ id: 'node-a', secondary: 'cluster-a' }],
                slurmBulkConfig()
            )
        ).rejects.toThrow('unexpected start failure')
        expect(window.maestro.displayModal).toHaveBeenCalledTimes(1)
        expect(window.maestro.displayModal).toHaveBeenCalledWith(
            expect.objectContaining({ title: 'Cancel Workflows' })
        )
    })
})
