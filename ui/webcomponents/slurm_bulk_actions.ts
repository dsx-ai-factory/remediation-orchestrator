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
    confirmBulkOperation,
    escapeHtml,
    readErrorMessage,
} from './bulk_progress'

type SelectedTableRow = {
    id: string
    secondary: string
}

type NodeIdentifier = {
    node_id: string
    cluster_id: string
}

type ResolvedWorkflow = {
    workflow_id: string
    run_id: string
    node_id: string
    cluster_id: string
}

type ResolveNodeWorkflowsResponse = {
    workflows?: ResolvedWorkflow[]
    nodes_without_workflows?: NodeIdentifier[]
    unverified_workflows?: ResolvedWorkflow[]
}

type BulkOperationConfig = {
    title: string
    confirmLabel: string
    confirmColor: 'brand' | 'warning'
    apiPath: string
    progressTitle: string
    failureTitle: string
}

type SlurmBulkConfig = {
    temporalUIBasePath: string
    tableId: string
}

const BULK_OPERATION_CONFIG: Record<string, BulkOperationConfig> = {
    restart: {
        title: 'Restart Workflows',
        confirmLabel: 'Restart Workflows',
        confirmColor: 'brand',
        apiPath: '/api/v1/script/bulk_restart_workflow',
        progressTitle: 'Bulk Restart',
        failureTitle: 'Failed to start bulk restart',
    },
    cancel: {
        title: 'Cancel Workflows',
        confirmLabel: 'Cancel Workflows',
        confirmColor: 'warning',
        apiPath: '/api/v1/script/bulk_cancel_workflow',
        progressTitle: 'Bulk Cancel',
        failureTitle: 'Failed to start bulk cancel',
    },
}

function selectedRowsToNodes(
    selectedRows: SelectedTableRow[]
): NodeIdentifier[] {
    return selectedRows.map(function selectedRowToNode(row) {
        return {
            node_id: row.id,
            cluster_id: row.secondary,
        }
    })
}

function uniqueWorkflows(workflows: ResolvedWorkflow[]): ResolvedWorkflow[] {
    const seen = new Set<string>()
    const unique: ResolvedWorkflow[] = []

    workflows.forEach(function appendFirstWorkflow(workflow) {
        const key = `${workflow.workflow_id}\u0000${workflow.run_id}`
        if (seen.has(key)) {
            return
        }
        seen.add(key)
        unique.push(workflow)
    })

    return unique
}

function nodeLabel(node: NodeIdentifier): string {
    return `${node.cluster_id}/${node.node_id}`
}

function nodeLabels(nodes: NodeIdentifier[]): string {
    return nodes
        .map(function formatNode(node) {
            return escapeHtml(nodeLabel(node))
        })
        .join(', ')
}

function errorMessage(error: unknown): string {
    if (error instanceof Error && error.message) {
        return error.message
    }
    if (typeof error === 'string' && error) {
        return error
    }
    return 'Unknown error'
}

function confirmationContent({
    workflows,
    nodes,
    unresolvedNodes,
    unverifiedWorkflows,
}: {
    workflows: ResolvedWorkflow[]
    nodes: NodeIdentifier[]
    unresolvedNodes: NodeIdentifier[]
    unverifiedWorkflows: ResolvedWorkflow[]
}): string {
    let content = `<p nve-text="body">Found <strong>${workflows.length}</strong> active ${window.maestro.pluralize('workflow', workflows.length)} across ${nodes.length} selected ${window.maestro.pluralize('node', nodes.length)}.</p>`
    if (unresolvedNodes.length > 0) {
        content += `<p nve-text="body muted" style="margin-top:var(--nve-ref-space-xs)">No workflows found for: ${nodeLabels(unresolvedNodes)}</p>`
    }
    if (unverifiedWorkflows.length > 0) {
        content += `<p nve-text="body muted" style="margin-top:var(--nve-ref-space-xs)">Active history workflows could not be verified in Temporal for: ${nodeLabels(unverifiedWorkflows)}</p>`
    }
    return content
}

function noSubmittableWorkflowsContent({
    nodes,
    unresolvedNodes,
    unverifiedWorkflows,
}: {
    nodes: NodeIdentifier[]
    unresolvedNodes: NodeIdentifier[]
    unverifiedWorkflows: ResolvedWorkflow[]
}): string {
    let content = ''
    if (unverifiedWorkflows.length > 0) {
        content += `<p nve-text="body">Active history workflows could not be verified in Temporal for: ${nodeLabels(unverifiedWorkflows)}.</p>`
    }
    if (unresolvedNodes.length > 0) {
        content += `<p nve-text="body muted" style="margin-top:var(--nve-ref-space-xs)">No workflows found for: ${nodeLabels(unresolvedNodes)}.</p>`
    }
    if (content !== '') {
        return content
    }
    return `<p nve-text="body">No active breakfix workflows found for the selected ${window.maestro.pluralize('node', nodes.length)}.</p>`
}

async function resolveNodeWorkflows(
    nodes: NodeIdentifier[]
): Promise<ResolveNodeWorkflowsResponse> {
    const resolveResponse = await window.maestro.fetch(
        '/api/v1/slurm/resolve_node_workflows',
        {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ nodes }),
        }
    )

    if (!resolveResponse.ok) {
        throw new Error(await readErrorMessage(resolveResponse))
    }

    return (await resolveResponse.json()) as ResolveNodeWorkflowsResponse
}

async function resolveSlurmNodeBulkOperation(
    operation: string,
    selectedRows: SelectedTableRow[],
    pageConfig: SlurmBulkConfig
): Promise<void> {
    const operationConfig = BULK_OPERATION_CONFIG[operation]
    if (!operationConfig) {
        throw new Error(`Unsupported bulk operation: ${operation}`)
    }

    const nodes = selectedRowsToNodes(selectedRows)

    let resolved: ResolveNodeWorkflowsResponse
    try {
        resolved = await resolveNodeWorkflows(nodes)
    } catch (error) {
        window.maestro.displayError({
            title: 'Slurm Bulk Action Error',
            error: new Error(errorMessage(error)),
        })
        return
    }

    const workflows = uniqueWorkflows(resolved.workflows ?? [])
    const unverifiedWorkflows = resolved.unverified_workflows ?? []
    const unresolvedNodes = resolved.nodes_without_workflows ?? []
    if (workflows.length === 0) {
        const title =
            unverifiedWorkflows.length > 0
                ? 'No Verified Workflows'
                : 'No Active Workflows'
        void window.maestro.displayModal({
            title,
            content: noSubmittableWorkflowsContent({
                nodes,
                unresolvedNodes,
                unverifiedWorkflows,
            }),
            buttons: [],
        })
        return
    }

    const confirmation = await confirmBulkOperation({
        title: operationConfig.title,
        content: confirmationContent({
            workflows,
            nodes,
            unresolvedNodes,
            unverifiedWorkflows,
        }),
        confirmLabel: operationConfig.confirmLabel,
        confirmColor: operationConfig.confirmColor,
        cancelLabel: 'Back',
    })

    if (!confirmation.confirmed) {
        return
    }

    await window.maestro.startBulkOperation({
        apiPath: operationConfig.apiPath,
        operation,
        workflows: workflows.map(function workflowIdentifier(workflow) {
            return {
                workflow_id: workflow.workflow_id,
                run_id: workflow.run_id,
            }
        }),
        reason: confirmation.form.reason,
        progressTitle: operationConfig.progressTitle,
        failureTitle: operationConfig.failureTitle,
        temporalUIBasePath: pageConfig.temporalUIBasePath,
        clearSelectionTableId: pageConfig.tableId,
    })
}

export default function registerSlurmBulkActions(): void {
    window.maestro.resolveSlurmNodeBulkOperation = resolveSlurmNodeBulkOperation
}
