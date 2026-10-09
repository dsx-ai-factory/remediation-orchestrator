// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { ampli } from './ampli'

export type BulkProgressConfig = {
    totalCount: number
    workflowId: string
    operation: string
    apiPath: string
    temporalUIBasePath: string
    tableId: string
}

export type WorkflowIdentifier = {
    workflow_id: string
    run_id: string
}

export type StartBulkOperationOptions = {
    apiPath: string
    operation: string
    workflows: WorkflowIdentifier[]
    reason?: string
    progressTitle: string
    failureTitle: string
    temporalUIBasePath: string
    clearSelectionTableId?: string
}

export type ConfirmBulkOperationOptions = {
    title: string
    content: string
    confirmLabel: string
    confirmColor?: 'brand' | 'danger' | 'warning' | 'neutral'
    cancelLabel?: string
    reasonLabel?: string
    reasonPlaceholder?: string
}

export type ConfirmBulkOperationResult = {
    confirmed: boolean
    form: Record<string, string>
}

type BulkOperationError = string | { workflow_id?: string; error?: string }

type BulkOperationProgressResponse = {
    total_count: number
    success_count: number
    failed_count: number
    completed?: boolean
    errors?: BulkOperationError[]
}

type StartBulkOperationResponse = {
    workflow_id?: unknown
}

type StartWorkflowIDResult =
    { ok: true; workflowID: string } | { ok: false; errorMessage: string }

const MODAL_ID = 'bulk-progress-modal'
const MAX_CONSECUTIVE_FAILURES = 10
const MAX_POLL_DURATION_MS = 30 * 60 * 1000
const POLL_REQUEST_TIMEOUT_MS = 10_000

let currentBulkOperationGeneration = 0

const OPERATION_TITLES: Record<string, string> = {
    restart: 'Bulk Restart',
    cancel: 'Bulk Cancel',
    terminate: 'Bulk Terminate',
    reindex: 'Bulk Reindex',
}

function operationTitle(operation: string): string {
    return OPERATION_TITLES[operation] ?? `Bulk ${operation}`
}

function trackBulkAction(
    operation: string,
    totalCount: number,
    successCount: number,
    failedCount: number,
    status: 'started' | 'completed'
): void {
    void ampli.bulkAction({
        operation,
        total_count: totalCount,
        success_count: successCount,
        failed_count: failedCount,
        status,
    })
}

function bumpBulkOperationGeneration(): number {
    currentBulkOperationGeneration++
    return currentBulkOperationGeneration
}

function isCurrentBulkOperation(generation: number): boolean {
    return generation === currentBulkOperationGeneration
}

export async function readErrorMessage(response: Response): Promise<string> {
    const jsonPayload = (await response
        .clone()
        .json()
        .catch(() => null)) as { error?: unknown } | null
    if (
        typeof jsonPayload?.error === 'string' &&
        jsonPayload.error.trim() !== ''
    ) {
        return jsonPayload.error
    }

    const text = await response.text().catch(() => '')
    if (text.trim() !== '') {
        return text
    }

    return 'Unknown error'
}

export function escapeHtml(value: string): string {
    const div = document.createElement('div')
    div.textContent = value
    return div.innerHTML
}

export function confirmBulkOperation({
    title,
    content,
    confirmLabel,
    confirmColor = 'brand',
    cancelLabel = 'Cancel',
    reasonLabel = 'Operation Reason',
    reasonPlaceholder = 'Enter reason for this operation...',
}: ConfirmBulkOperationOptions): Promise<ConfirmBulkOperationResult> {
    return window.maestro.displayModal({
        title,
        content,
        formContent: `
            <nve-textarea>
                <label slot="label">${escapeHtml(reasonLabel)} <span style="color:var(--nve-ref-color-red-tomato-600)">*</span></label>
                <textarea name="reason" placeholder="${escapeHtml(reasonPlaceholder)}" required></textarea>
            </nve-textarea>
        `,
        buttons: [
            { label: confirmLabel, color: confirmColor, value: 'confirm' },
        ],
        cancelLabel,
    })
}

function requireElement<T extends HTMLElement>(
    root: ParentNode,
    selector: string
): T {
    const el = root.querySelector<T>(selector)
    if (!el) {
        throw new Error(`progress dialog missing ${selector}`)
    }
    return el
}

function setCopyButtonValue(
    root: ParentNode,
    selector: string,
    value: string
): void {
    const el = requireElement<HTMLElement>(root, selector)
    el.setAttribute('value', value)
    ;(el as HTMLElement & { value?: string }).value = value
}

function formatBulkOperationResults(
    progressTitle: string,
    progress: BulkOperationProgressResponse
): string {
    let text = `=== ${progressTitle.toUpperCase()} RESULTS ===\n\n`
    text += `Total: ${progress.total_count}\n`
    text += `Successful: ${progress.success_count}\n`
    text += `Failed: ${progress.failed_count}\n\n`

    if (Array.isArray(progress.errors) && progress.errors.length > 0) {
        text += 'ERRORS:\n'
        progress.errors.forEach(function appendError(error) {
            if (typeof error === 'string') {
                text += `- ${error}\n`
                return
            }

            if (error.workflow_id && error.error) {
                text += `- ${error.workflow_id}: ${error.error}\n`
                return
            }

            if (error.error) {
                text += `- ${error.error}\n`
            }
        })
    }

    return text
}

async function readBulkOperationProgress(
    response: Response
): Promise<BulkOperationProgressResponse> {
    return (await response.json()) as BulkOperationProgressResponse
}

async function readStartWorkflowID(
    response: Response
): Promise<StartWorkflowIDResult> {
    let payload: StartBulkOperationResponse
    try {
        payload = (await response.json()) as StartBulkOperationResponse
    } catch {
        return { ok: false, errorMessage: 'invalid start response' }
    }

    if (
        typeof payload.workflow_id !== 'string' ||
        payload.workflow_id.trim() === ''
    ) {
        return { ok: false, errorMessage: 'missing workflow_id in response' }
    }

    return { ok: true, workflowID: payload.workflow_id }
}

async function fetchWithTimeout(
    input: RequestInfo | URL,
    init?: RequestInit
): Promise<Response> {
    const controller = new AbortController()
    const timeoutID = window.setTimeout(function abortPollRequest() {
        controller.abort()
    }, POLL_REQUEST_TIMEOUT_MS)

    try {
        return await window.maestro.fetch(input, {
            ...init,
            signal: controller.signal,
        })
    } finally {
        window.clearTimeout(timeoutID)
    }
}

function createProgressDialog({
    totalCount,
    workflowId,
    progressTitle,
    temporalUIBasePath,
}: {
    totalCount: number
    workflowId: string
    progressTitle: string
    temporalUIBasePath: string
}): HTMLElement {
    document.getElementById(MODAL_ID)?.remove()

    const dialog = document.createElement('nve-dialog')
    dialog.id = MODAL_ID
    dialog.setAttribute('modal', '')
    dialog.setAttribute('closable', '')

    dialog.innerHTML = `
        <nve-dialog-header>
            <h3 nve-text="heading semibold" data-progress-title>${escapeHtml(progressTitle)} in Progress</h3>
        </nve-dialog-header>
        <div nve-layout="column gap:md align:stretch">
            <nve-alert-group status="accent" data-progress-alert>
                <nve-alert data-progress-alert-text>This operation is running in the background. You can close this window anytime.</nve-alert>
            </nve-alert-group>
            <div nve-layout="column gap:xs">
                <div nve-layout="row justify:between">
                    <span nve-text="body">Total workflows:</span>
                    <span nve-text="body emphasis" data-progress-total>${totalCount}</span>
                </div>
                <div nve-layout="row justify:between">
                    <span nve-text="body" style="color:var(--nve-ref-color-green-grass-700)">Successful:</span>
                    <span nve-text="body emphasis" data-progress-success style="color:var(--nve-ref-color-green-grass-700)">0</span>
                </div>
                <div nve-layout="row justify:between">
                    <span nve-text="body" style="color:var(--nve-ref-color-red-tomato-700)">Failed:</span>
                    <span nve-text="body emphasis" data-progress-failed style="color:var(--nve-ref-color-red-tomato-700)">0</span>
                </div>
            </div>
            <nve-progress-bar data-progress-bar value="0"></nve-progress-bar>
            <p nve-text="body muted" style="text-align:center" data-progress-status>Processing workflows...</p>
            <div data-progress-results style="display:grid;grid-template-rows:0fr;transition:grid-template-rows 0.3s ease-out;width:100%">
                <div nve-layout="column gap:xs" style="width:100%;overflow:hidden;min-height:0">
                    <div style="display:flex;justify-content:space-between;align-items:center;width:100%">
                        <span nve-text="label">Results</span>
                        <nve-copy-button container="flat" size="md" onclick="maestro.copyToClipboard(this.getAttribute('value'), { tooltipTrigger: this })" aria-label="Copy results to clipboard" data-copy-results></nve-copy-button>
                    </div>
                    <nve-codeblock data-results-text style="--white-space: pre-wrap; max-height:400px;overflow:auto;"> </nve-codeblock>
                </div>
            </div>
        </div>
        <nve-dialog-footer>
            ${
                temporalUIBasePath
                    ? `<temporal-button
                        workflow-id="${escapeHtml(workflowId)}"
                        temporal-ui-base-path="${escapeHtml(temporalUIBasePath)}">
                    </temporal-button>`
                    : ''
            }
            <nve-button onclick="document.getElementById('${MODAL_ID}')?.hidePopover()">
                Close
            </nve-button>
        </nve-dialog-footer>
    `

    dialog.addEventListener('close', function onDialogClose(event) {
        if (event.target === dialog) {
            dialog.remove()
        }
    })

    const dialogsContainer = document.getElementById('global-dialogs')
    if (!dialogsContainer) {
        throw new Error('global-dialogs container not found')
    }

    dialog.hidden = true
    dialogsContainer.appendChild(dialog)
    requestAnimationFrame(function showDialog() {
        dialog.hidden = false
    })

    return dialog
}

function isCurrentProgressDialog(dialog: HTMLElement): boolean {
    return dialog.isConnected && document.getElementById(MODAL_ID) === dialog
}

async function pollBulkOperationProgress({
    dialog,
    apiPath,
    workflowId,
    operation,
    progressTitle,
    clearSelectionTableId,
}: {
    dialog: HTMLElement
    apiPath: string
    workflowId: string
    operation: string
    progressTitle: string
    clearSelectionTableId?: string
}): Promise<void> {
    const pollStartTime = Date.now()
    let completed = false
    let consecutiveFailures = 0

    while (!completed && isCurrentProgressDialog(dialog)) {
        if (Date.now() - pollStartTime > MAX_POLL_DURATION_MS) {
            break
        }

        // eslint-disable-next-line no-await-in-loop
        await new Promise((resolve) => setTimeout(resolve, 500))
        if (!isCurrentProgressDialog(dialog)) {
            return
        }

        try {
            // eslint-disable-next-line no-await-in-loop
            const progressResponse = await fetchWithTimeout(
                `${apiPath}/${workflowId}`
            )
            if (!progressResponse.ok) {
                consecutiveFailures++
                if (consecutiveFailures >= MAX_CONSECUTIVE_FAILURES) {
                    break
                }
                continue
            }

            consecutiveFailures = 0
            // eslint-disable-next-line no-await-in-loop
            const progress = await readBulkOperationProgress(progressResponse)
            if (!isCurrentProgressDialog(dialog)) {
                return
            }

            const total = progress.total_count
            const success = progress.success_count
            const failed = progress.failed_count
            const processed = success + failed
            const percent =
                total > 0 ? Math.round((processed / total) * 100) : 0

            requireElement(dialog, '[data-progress-success]').textContent =
                String(success)
            requireElement(dialog, '[data-progress-failed]').textContent =
                String(failed)
            requireElement(dialog, '[data-progress-bar]').setAttribute(
                'value',
                String(percent)
            )

            if (progress.completed) {
                completed = true

                requireElement(dialog, '[data-progress-title]').textContent =
                    `${progressTitle} Complete`
                requireElement(dialog, '[data-progress-status]').textContent =
                    'Complete'

                const resultsText = formatBulkOperationResults(
                    progressTitle,
                    progress
                )
                requireElement(dialog, '[data-results-text]').textContent =
                    resultsText
                setCopyButtonValue(dialog, '[data-copy-results]', resultsText)
                requireElement<HTMLElement>(
                    dialog,
                    '[data-progress-results]'
                ).style.gridTemplateRows = '1fr'
                trackBulkAction(operation, total, success, failed, 'completed')

                if (clearSelectionTableId) {
                    window.maestro.Table.get(
                        clearSelectionTableId
                    ).clearSelections()
                }
            } else {
                requireElement(dialog, '[data-progress-status]').textContent =
                    `Processing ${processed} of ${total}...`
            }
        } catch (error) {
            consecutiveFailures++
            console.error('Error polling bulk operation progress:', error)
            if (consecutiveFailures >= MAX_CONSECUTIVE_FAILURES) {
                break
            }
        }
    }

    if (!completed) {
        if (!isCurrentProgressDialog(dialog)) {
            return
        }

        const message =
            consecutiveFailures >= MAX_CONSECUTIVE_FAILURES
                ? 'Connection lost. The operation continues in the background.'
                : 'Polling timed out. The operation continues in the background.'
        requireElement(dialog, '[data-progress-status]').textContent = message
        requireElement(dialog, '[data-progress-alert-text]').textContent =
            message
        requireElement(dialog, '[data-progress-alert]').setAttribute(
            'status',
            'warning'
        )
    }
}

function displayStartError(failureTitle: string, errorMessage: string): void {
    window.maestro.displayError({
        title: failureTitle,
        error: new Error(errorMessage),
    })
}

export async function startBulkOperation({
    apiPath,
    operation,
    workflows,
    reason,
    progressTitle,
    failureTitle,
    temporalUIBasePath,
    clearSelectionTableId,
}: StartBulkOperationOptions): Promise<void> {
    const operationGeneration = bumpBulkOperationGeneration()
    const requestBody: { workflows: WorkflowIdentifier[]; reason?: string } = {
        workflows,
    }
    if (reason !== undefined) {
        requestBody.reason = reason
    }

    let startResponse: Response
    try {
        startResponse = await window.maestro.fetch(apiPath, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(requestBody),
        })
    } catch (error) {
        const errorMessage =
            error instanceof Error && error.message
                ? error.message
                : typeof error === 'string' && error
                  ? error
                  : 'Unknown error'
        if (!isCurrentBulkOperation(operationGeneration)) {
            return
        }
        displayStartError(failureTitle, errorMessage)
        return
    }

    if (!isCurrentBulkOperation(operationGeneration)) {
        return
    }

    if (!startResponse.ok) {
        const errorMessage = await readErrorMessage(startResponse)
        if (!isCurrentBulkOperation(operationGeneration)) {
            return
        }
        displayStartError(failureTitle, errorMessage)
        return
    }

    const startResult = await readStartWorkflowID(startResponse)
    if (!isCurrentBulkOperation(operationGeneration)) {
        return
    }
    if (!startResult.ok) {
        displayStartError(failureTitle, startResult.errorMessage)
        return
    }
    const workflowID = startResult.workflowID
    trackBulkAction(operation, workflows.length, 0, 0, 'started')

    const dialog = createProgressDialog({
        totalCount: workflows.length,
        workflowId: workflowID,
        progressTitle,
        temporalUIBasePath,
    })
    await pollBulkOperationProgress({
        dialog,
        apiPath,
        workflowId: workflowID,
        operation,
        progressTitle,
        clearSelectionTableId,
    })
}

export function startBulkProgress(config: BulkProgressConfig): void {
    bumpBulkOperationGeneration()
    const progressTitle = operationTitle(config.operation)
    trackBulkAction(config.operation, config.totalCount, 0, 0, 'started')
    const dialog = createProgressDialog({
        totalCount: config.totalCount,
        workflowId: config.workflowId,
        progressTitle,
        temporalUIBasePath: config.temporalUIBasePath,
    })
    void pollBulkOperationProgress({
        dialog,
        apiPath: config.apiPath,
        workflowId: config.workflowId,
        operation: config.operation,
        progressTitle,
        clearSelectionTableId: config.tableId,
    })
}
