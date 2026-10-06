// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import {
    afterEach,
    beforeEach,
    describe,
    expect,
    jest,
    test,
} from '@jest/globals'
import { ampli } from './ampli'
import { startBulkOperation, startBulkProgress } from './bulk_progress'

const clearSelections = jest.fn()
const POLL_REQUEST_TIMEOUT_MS = 10_000
const MAX_POLL_DURATION_MS = 30 * 60 * 1000

type Deferred<T> = {
    promise: Promise<T>
    resolve: (value: T) => void
    reject: (reason?: unknown) => void
}

function deferred<T>(): Deferred<T> {
    let resolve!: (value: T) => void
    let reject!: (reason?: unknown) => void
    const promise = new Promise<T>(function executor(
        promiseResolve,
        promiseReject
    ) {
        resolve = promiseResolve
        reject = promiseReject
    })
    return { promise, resolve, reject }
}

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
    return response as unknown as Response
}

function malformedJsonResponse(): Response {
    const response = {
        ok: true,
        status: 200,
        json: async function json() {
            throw new Error('invalid json')
        },
        text: async function text() {
            return 'not json'
        },
        clone: function clone() {
            return response
        },
    }
    return response as unknown as Response
}

function bulkProgressPayload(completed = true): unknown {
    return {
        total_count: 1,
        success_count: completed ? 1 : 0,
        failed_count: 0,
        completed,
    }
}

function maestroFetch(): jest.MockedFunction<typeof window.maestro.fetch> {
    return window.maestro.fetch as jest.MockedFunction<
        typeof window.maestro.fetch
    >
}

function bulkActionMock(): jest.MockedFunction<typeof ampli.bulkAction> {
    return ampli.bulkAction as jest.MockedFunction<typeof ampli.bulkAction>
}

function startRequestBody(): Record<string, unknown> {
    const startCall = maestroFetch().mock.calls.find(function isStartCall([
        _input,
        init,
    ]) {
        return init?.method === 'POST'
    })
    expect(startCall).toBeDefined()
    const body = startCall![1]?.body
    expect(typeof body).toBe('string')
    return JSON.parse(body as string) as Record<string, unknown>
}

function defaultStartOptions(
    overrides: Partial<Parameters<typeof startBulkOperation>[0]> = {}
): Parameters<typeof startBulkOperation>[0] {
    return {
        apiPath: '/api/bulk',
        operation: 'cancel',
        workflows: [{ workflow_id: 'workflow', run_id: 'run' }],
        reason: 'test',
        progressTitle: 'Bulk Cancel',
        failureTitle: 'Failed to start bulk cancel',
        temporalUIBasePath: '/temporal',
        ...overrides,
    }
}

function requestKey(input: RequestInfo | URL): string {
    if (typeof input === 'string') {
        return input
    }
    if (input instanceof URL) {
        return input.toString()
    }
    return input.url
}

function currentProgressTitle(): string | undefined {
    return (
        document
            .getElementById('bulk-progress-modal')
            ?.querySelector('[data-progress-title]')?.textContent ?? undefined
    )
}

function resolveProgress(
    pendingProgress: Map<string, (response: Response) => void>,
    url: string,
    payload: unknown
): void {
    const resolve = pendingProgress.get(url)
    expect(resolve).toBeDefined()
    resolve!(jsonResponse(payload))
}

async function completeCurrentOperation(
    pendingProgress: Map<string, (response: Response) => void>,
    workflowId = 'workflow-2'
): Promise<void> {
    await jest.advanceTimersByTimeAsync(500)
    resolveProgress(
        pendingProgress,
        `/api/bulk/${workflowId}`,
        bulkProgressPayload()
    )
}

async function advanceHungPollFailures(count: number): Promise<void> {
    for (let i = 0; i < count; i++) {
        // eslint-disable-next-line no-await-in-loop
        await jest.advanceTimersByTimeAsync(500)
        // eslint-disable-next-line no-await-in-loop
        await flushPromises()
        // eslint-disable-next-line no-await-in-loop
        await jest.advanceTimersByTimeAsync(POLL_REQUEST_TIMEOUT_MS)
        // eslint-disable-next-line no-await-in-loop
        await flushPromises()
    }
}

async function advanceRepeatedPollFailures(count: number): Promise<void> {
    for (let i = 0; i < count; i++) {
        // eslint-disable-next-line no-await-in-loop
        await jest.advanceTimersByTimeAsync(500)
    }
    await flushPromises()
}

async function startTwoOperationsWithFirstStartDeferred(): Promise<{
    firstStartResponse: Deferred<Response>
    firstOperation: Promise<void>
    secondOperation: Promise<void>
    pendingProgress: Map<string, (response: Response) => void>
}> {
    const firstStartResponse = deferred<Response>()
    const pendingProgress = new Map<string, (response: Response) => void>()
    let startCount = 0
    maestroFetch().mockImplementation(function mockFetch(url, init) {
        if (init?.method === 'POST') {
            startCount++
            if (startCount === 1) {
                return firstStartResponse.promise
            }
            return Promise.resolve(jsonResponse({ workflow_id: 'workflow-2' }))
        }

        return new Promise<Response>(function waitForProgress(resolve) {
            pendingProgress.set(requestKey(url), resolve)
        })
    })

    const firstOperation = startBulkOperation(
        defaultStartOptions({
            workflows: [{ workflow_id: 'first', run_id: 'run-1' }],
        })
    )
    await flushPromises()

    const secondOperation = startBulkOperation(
        defaultStartOptions({
            operation: 'restart',
            workflows: [{ workflow_id: 'second', run_id: 'run-2' }],
            progressTitle: 'Bulk Restart',
            failureTitle: 'Failed to start bulk restart',
        })
    )
    await flushPromises()

    expect(currentProgressTitle()).toBe('Bulk Restart in Progress')
    return {
        firstStartResponse,
        firstOperation,
        secondOperation,
        pendingProgress,
    }
}

async function flushPromises(): Promise<void> {
    await Promise.resolve()
    await Promise.resolve()
}

beforeEach(() => {
    jest.useFakeTimers()
    clearSelections.mockClear()
    document.body.innerHTML = '<div id="global-dialogs"></div>'
    window.requestAnimationFrame = function requestAnimationFrame(callback) {
        callback(0)
        return 0
    }
    ;(window as any).maestro = {
        fetch: jest.fn(),
        displayModal: jest.fn(),
        displayError: jest.fn(),
        copyToClipboard: jest.fn(),
        Table: {
            get: jest.fn(function getTable() {
                return { clearSelections }
            }),
        },
    }
    jest.spyOn(ampli, 'bulkAction').mockImplementation(function bulkAction() {
        return undefined as unknown as ReturnType<typeof ampli.bulkAction>
    })
})

afterEach(() => {
    jest.useRealTimers()
    jest.restoreAllMocks()
})

describe('startBulkOperation', () => {
    test('omits the Temporal link when the authorized base URL is empty', async () => {
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }
            return Promise.resolve(jsonResponse(bulkProgressPayload(false)))
        })

        void startBulkOperation(defaultStartOptions({ temporalUIBasePath: '' }))
        await flushPromises()

        expect(
            document
                .getElementById('bulk-progress-modal')
                ?.querySelector('temporal-button')
        ).toBeNull()
    })

    for (const staleCase of [
        {
            name: 'successful start response',
            resolveFirstStart(firstStartResponse: Deferred<Response>) {
                firstStartResponse.resolve(
                    jsonResponse({ workflow_id: 'workflow-1' })
                )
            },
            assertAfterResolve(
                pendingProgress: Map<string, (response: Response) => void>
            ) {
                expect(pendingProgress.has('/api/bulk/workflow-1')).toBe(false)
            },
        },
        {
            name: 'start failure',
            resolveFirstStart(firstStartResponse: Deferred<Response>) {
                firstStartResponse.reject(new Error('first start failed'))
            },
            assertAfterResolve() {
                expect(window.maestro.displayError).not.toHaveBeenCalled()
            },
        },
        {
            name: 'malformed start response',
            resolveFirstStart(firstStartResponse: Deferred<Response>) {
                firstStartResponse.resolve(malformedJsonResponse())
            },
            assertAfterResolve() {
                expect(window.maestro.displayError).not.toHaveBeenCalled()
            },
        },
    ]) {
        test(`does not let an older ${staleCase.name} cover the current progress dialog`, async () => {
            const {
                firstStartResponse,
                firstOperation,
                secondOperation,
                pendingProgress,
            } = await startTwoOperationsWithFirstStartDeferred()

            staleCase.resolveFirstStart(firstStartResponse)
            await flushPromises()

            expect(currentProgressTitle()).toBe('Bulk Restart in Progress')
            staleCase.assertAfterResolve(pendingProgress)

            await completeCurrentOperation(pendingProgress)
            await Promise.all([firstOperation, secondOperation])

            expect(currentProgressTitle()).toBe('Bulk Restart Complete')
        })
    }

    test('does not let an older poller update the current progress dialog', async () => {
        const pendingProgress = new Map<string, (response: Response) => void>()
        let startCount = 0
        maestroFetch().mockImplementation(function mockFetch(url, init) {
            if (init?.method === 'POST') {
                startCount++
                return Promise.resolve(
                    jsonResponse({ workflow_id: `workflow-${startCount}` })
                )
            }

            return new Promise<Response>(function waitForProgress(resolve) {
                pendingProgress.set(requestKey(url), resolve)
            })
        })

        const firstOperation = startBulkOperation(
            defaultStartOptions({
                workflows: [{ workflow_id: 'first', run_id: 'run-1' }],
            })
        )
        await flushPromises()
        await jest.advanceTimersByTimeAsync(500)

        const secondOperation = startBulkOperation(
            defaultStartOptions({
                operation: 'restart',
                workflows: [{ workflow_id: 'second', run_id: 'run-2' }],
                progressTitle: 'Bulk Restart',
                failureTitle: 'Failed to start bulk restart',
            })
        )
        await flushPromises()

        expect(currentProgressTitle()).toBe('Bulk Restart in Progress')

        resolveProgress(
            pendingProgress,
            '/api/bulk/workflow-1',
            bulkProgressPayload()
        )
        await flushPromises()
        expect(currentProgressTitle()).toBe('Bulk Restart in Progress')

        await completeCurrentOperation(pendingProgress)
        await Promise.all([firstOperation, secondOperation])

        expect(currentProgressTitle()).toBe('Bulk Restart Complete')
    })

    for (const failureCase of [
        {
            name: 'starting the operation fails',
            response: jsonResponse({ error: 'Temporal is unavailable' }, 503),
            errorMessage: 'Temporal is unavailable',
        },
        {
            name: 'the start response omits workflow_id',
            response: jsonResponse({}),
            errorMessage: 'missing workflow_id in response',
        },
        {
            name: 'a successful start response is malformed',
            response: malformedJsonResponse(),
            errorMessage: 'invalid start response',
        },
    ]) {
        test(`shows an error notification when ${failureCase.name}`, async () => {
            maestroFetch().mockResolvedValue(failureCase.response)

            await startBulkOperation(defaultStartOptions())

            expect(window.maestro.displayError).toHaveBeenCalledWith({
                title: 'Failed to start bulk cancel',
                error: expect.objectContaining({
                    message: failureCase.errorMessage,
                }),
            })
            expect(document.getElementById('bulk-progress-modal')).toBeNull()
        })
    }

    test('tracks shared start and completion analytics', async () => {
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }
            return Promise.resolve(jsonResponse(bulkProgressPayload()))
        })

        const operation = startBulkOperation(defaultStartOptions())
        await flushPromises()
        await jest.advanceTimersByTimeAsync(500)
        await operation

        expect(bulkActionMock()).toHaveBeenNthCalledWith(1, {
            operation: 'cancel',
            total_count: 1,
            success_count: 0,
            failed_count: 0,
            status: 'started',
        })
        expect(bulkActionMock()).toHaveBeenNthCalledWith(2, {
            operation: 'cancel',
            total_count: 1,
            success_count: 1,
            failed_count: 0,
            status: 'completed',
        })
    })

    test('includes reason in the start request body when provided', async () => {
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }
            return Promise.resolve(jsonResponse(bulkProgressPayload()))
        })

        const operation = startBulkOperation(defaultStartOptions())
        await flushPromises()
        await jest.advanceTimersByTimeAsync(500)
        await operation

        expect(startRequestBody()).toEqual({
            workflows: [{ workflow_id: 'workflow', run_id: 'run' }],
            reason: 'test',
        })
    })

    test('omits reason from the start request body when not provided', async () => {
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }
            return Promise.resolve(jsonResponse(bulkProgressPayload()))
        })

        const { reason: _reason, ...options } = defaultStartOptions()
        const operation = startBulkOperation(options)
        await flushPromises()
        await jest.advanceTimersByTimeAsync(500)
        await operation

        expect(startRequestBody()).toEqual({
            workflows: [{ workflow_id: 'workflow', run_id: 'run' }],
        })
    })
})

describe('startBulkProgress', () => {
    test('aborts hung progress requests and shows the connection warning', async () => {
        const pollSignals: AbortSignal[] = []
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }

            const signal = init?.signal
            if (!signal) {
                throw new Error('poll request missing abort signal')
            }
            pollSignals.push(signal)
            return new Promise<Response>(function waitForAbort(
                _resolve,
                reject
            ) {
                signal.addEventListener(
                    'abort',
                    function rejectAbortedPoll() {
                        reject(new Error('aborted'))
                    },
                    { once: true }
                )
            })
        })

        const operation = startBulkOperation(defaultStartOptions())
        await flushPromises()

        await advanceHungPollFailures(10)
        await operation

        const dialog = document.getElementById('bulk-progress-modal')!
        expect(pollSignals).toHaveLength(10)
        expect(pollSignals.every((signal) => signal.aborted)).toBe(true)
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Connection lost. The operation continues in the background.')
    })

    test('shows a timeout warning when polling keeps succeeding without completion', async () => {
        maestroFetch().mockImplementation(function mockFetch(_url, init) {
            if (init?.method === 'POST') {
                return Promise.resolve(
                    jsonResponse({ workflow_id: 'workflow' })
                )
            }
            return Promise.resolve(jsonResponse(bulkProgressPayload(false)))
        })

        const operation = startBulkOperation(defaultStartOptions())
        await jest.advanceTimersByTimeAsync(0)
        const pollStartedAt = Date.now()
        const dialog = document.getElementById('bulk-progress-modal')!

        await jest.advanceTimersByTimeAsync(500)
        expect(maestroFetch()).toHaveBeenCalledTimes(2)
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Processing 0 of 1...')

        // Skip thousands of polling timers while exercising both sides of the deadline.
        jest.setSystemTime(pollStartedAt + MAX_POLL_DURATION_MS - 1000)
        await jest.advanceTimersByTimeAsync(500)
        expect(maestroFetch()).toHaveBeenCalledTimes(3)
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Processing 0 of 1...')

        await jest.advanceTimersByTimeAsync(500)
        expect(maestroFetch()).toHaveBeenCalledTimes(4)
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Processing 0 of 1...')

        await jest.advanceTimersByTimeAsync(500)
        await operation
        expect(maestroFetch()).toHaveBeenCalledTimes(5)
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Polling timed out. The operation continues in the background.')
        expect(
            dialog
                .querySelector('[data-progress-alert]')
                ?.getAttribute('status')
        ).toBe('warning')
    })

    test('shows a connection warning after repeated polling failures', async () => {
        maestroFetch().mockResolvedValue(jsonResponse({ error: 'down' }, 503))

        startBulkProgress({
            totalCount: 1,
            workflowId: 'workflow',
            operation: 'cancel',
            apiPath: '/api/progress',
            temporalUIBasePath: '/temporal',
            tableId: 'slurm-nodes',
        })

        await advanceRepeatedPollFailures(10)

        const dialog = document.getElementById('bulk-progress-modal')!
        expect(
            dialog
                .querySelector('[data-progress-alert]')
                ?.getAttribute('status')
        ).toBe('warning')
        expect(
            dialog.querySelector('[data-progress-status]')?.textContent
        ).toBe('Connection lost. The operation continues in the background.')
    })

    test('keeps legacy progress callers clearing table selection on completion', async () => {
        maestroFetch().mockResolvedValue(jsonResponse(bulkProgressPayload()))

        startBulkProgress({
            totalCount: 1,
            workflowId: 'workflow',
            operation: 'restart',
            apiPath: '/api/progress',
            temporalUIBasePath: '/temporal',
            tableId: 'slurm-nodes',
        })
        await jest.advanceTimersByTimeAsync(500)
        await flushPromises()

        const dialog = document.getElementById('bulk-progress-modal')!
        expect(dialog.querySelector('[data-progress-title]')?.textContent).toBe(
            'Bulk Restart Complete'
        )
        expect(clearSelections).toHaveBeenCalledTimes(1)
        expect(bulkActionMock()).toHaveBeenNthCalledWith(1, {
            operation: 'restart',
            total_count: 1,
            success_count: 0,
            failed_count: 0,
            status: 'started',
        })
        expect(bulkActionMock()).toHaveBeenNthCalledWith(2, {
            operation: 'restart',
            total_count: 1,
            success_count: 1,
            failed_count: 0,
            status: 'completed',
        })
    })
})
