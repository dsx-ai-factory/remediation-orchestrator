// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Line number linking utilities for script_workflow_timeline
// These functions are extracted for unit testing

/**
 * Parses a line number from a URL hash string.
 * @param {string} hash - The URL hash (e.g., "#L42")
 * @returns {number|null} - The line number or null if invalid
 */
export const parseLineNumberFromHash = (hash) => {
    if (!hash || !hash.startsWith('#L')) {
        return null
    }
    const lineNumber = parseInt(hash.substring(2), 10)
    return !isNaN(lineNumber) && lineNumber > 0 ? lineNumber : null
}

/**
 * Gets the time range that the workflow timeline uses.
 *
 * @param {Array} events - Raw workflow analysis events
 * @param {string|null} workflowStartTime - Workflow start timestamp
 * @param {string|null} workflowEndTime - Workflow close timestamp
 * @param {number} currentTime - Current time in milliseconds
 * @returns {{start: number, end: number}} - Timeline time range
 */
export function getWorkflowTimeRange(
    events,
    workflowStartTime,
    workflowEndTime,
    currentTime = Date.now()
) {
    if (!events || events.length === 0) {
        return { start: currentTime, end: currentTime + 1000 }
    }

    const parsedWorkflowStart = workflowStartTime
        ? new Date(workflowStartTime).getTime()
        : null
    const parsedWorkflowEnd = workflowEndTime
        ? new Date(workflowEndTime).getTime()
        : null
    const workflowStart = Number.isFinite(parsedWorkflowStart)
        ? parsedWorkflowStart
        : null
    const workflowEnd =
        Number.isFinite(parsedWorkflowEnd) && parsedWorkflowEnd >= 0
            ? parsedWorkflowEnd
            : null

    let eventMinTime = Infinity
    for (const event of events) {
        for (const timestamp of [
            event.timing?.timestamp,
            event.details?.timestamp,
        ]) {
            if (!timestamp) continue
            const parsedTimestamp = new Date(timestamp).getTime()
            if (Number.isFinite(parsedTimestamp)) {
                eventMinTime = Math.min(eventMinTime, parsedTimestamp)
            }
        }
    }

    const start = workflowStart ?? eventMinTime
    const end = workflowEnd ?? currentTime
    return {
        start: Number.isFinite(start) ? start : currentTime,
        end: Number.isFinite(end) ? end : currentTime + 1000,
    }
}

export function isWorkflowRunning(workflowEndTime) {
    if (!workflowEndTime) return true
    const parsedWorkflowEnd = new Date(workflowEndTime).getTime()
    return !Number.isFinite(parsedWorkflowEnd) || parsedWorkflowEnd < 0
}

/**
 * Formats a timeline duration for the workflow summary.
 *
 * @param {number} durationMs - Duration in milliseconds
 * @returns {string} - Human-readable duration
 */
export function formatWorkflowDuration(durationMs) {
    const normalizedDuration = Math.max(0, durationMs)
    const days = Math.floor(normalizedDuration / (1000 * 60 * 60 * 24))
    const hours = Math.floor(
        (normalizedDuration % (1000 * 60 * 60 * 24)) / (1000 * 60 * 60)
    )
    const minutes = Math.floor(
        (normalizedDuration % (1000 * 60 * 60)) / (1000 * 60)
    )
    const seconds = Math.floor((normalizedDuration % (1000 * 60)) / 1000)

    if (days > 0) return `${days}d ${hours}h ${minutes}m`
    if (hours > 0) return `${hours}h ${minutes}m ${seconds}s`
    if (minutes > 0) return `${minutes}m ${seconds}s`
    return `${seconds}s`
}

/**
 * Normalizes workflow status values from live and imported analysis data.
 *
 * @param {string} workflowStatus - Workflow status from the analysis response
 * @returns {string} - Workflow status without the Temporal enum prefix
 */
export function normalizeWorkflowStatus(workflowStatus) {
    return (workflowStatus || '').replace('WORKFLOW_EXECUTION_STATUS_', '')
}

/**
 * Maps a Temporal workflow status to an NVIDIA Elements badge status.
 *
 * @param {string} workflowStatus - Workflow status from the analysis response
 * @returns {string} - NVIDIA Elements badge status
 */
export function getWorkflowBadgeStatus(workflowStatus) {
    const normalizedStatus = normalizeWorkflowStatus(workflowStatus)
    const statusMap = {
        RUNNING: 'running',
        COMPLETED: 'finished',
        FAILED: 'failed',
        TIMED_OUT: 'failed',
        CANCELED: 'ignored',
        TERMINATED: 'failed',
    }
    return statusMap[normalizedStatus] || 'unknown'
}

/**
 * Finds an item at a specific line number in the timeline tree and returns
 * the item along with its parent IDs.
 * @param {Array} items - The timeline tree items
 * @param {number} targetIndex - The target line number (1-indexed)
 * @param {Array} parents - Array of parent item IDs
 * @returns {Object|null} - Object with {item, parents} or null if not found
 */
export const findItemAndParents = (items, targetIndex, parents) => {
    for (const item of items) {
        if (item.originalIndex === targetIndex) {
            return { item, parents }
        }

        if (item.children && item.children.length > 0) {
            const result = findItemAndParents(item.children, targetIndex, [
                ...parents,
                item.id,
            ])
            if (result) return result
        }
    }
    return null
}

/**
 * Finds the timeline item that contains a raw analysis event.
 *
 * @param {Array} items - The timeline tree items
 * @param {number} sequenceID - Raw analysis event sequence ID
 * @param {Array} parents - Array of parent item IDs
 * @returns {Object|null} - Object with {item, parents} or null if not found
 */
export function findItemBySequenceID(items, sequenceID, parents = []) {
    for (const item of items || []) {
        if (
            item.startEvent?.sequence_id === sequenceID ||
            item.endEvent?.sequence_id === sequenceID
        ) {
            return { item, parents }
        }

        const result = findItemBySequenceID(item.children || [], sequenceID, [
            ...parents,
            item.id,
        ])
        if (result) return result
    }
    return null
}

/**
 * Expands parent items by removing them from the collapsed items set.
 * @param {Set} collapsedItems - The current set of collapsed item IDs
 * @param {Array} parentIds - Array of parent IDs to expand
 * @returns {Set} - New set with parent IDs removed
 */
export const expandParentItems = (collapsedItems, parentIds) => {
    const next = new Set(collapsedItems)
    parentIds.forEach((parentId) => {
        return next.delete(parentId)
    })
    return next
}

const timelineErrorTypes = new Set([
    'ActivityFailed',
    'FunctionError',
    'ChildWorkflowFailed',
    'OnFailureHandlerStarted',
])

/**
 * Returns whether a timeline item represents any supported error shape.
 *
 * @param {Object} item - A timeline item
 * @returns {boolean} - Whether the item should appear in error navigation
 */
export function isTimelineErrorItem(item) {
    return Boolean(
        timelineErrorTypes.has(item?.type) ||
        item?.error ||
        item?.endEvent?.timing?.failure_details
    )
}

const analysisEventTimelineTypes = {
    ActivityFail: 'ActivityFailed',
    ChildWorkflowFail: 'ChildWorkflowFailed',
}

/**
 * Classifies a raw workflow analysis event with the timeline error rules.
 *
 * @param {Object} event - Raw workflow analysis event
 * @returns {boolean} - Whether the event represents a timeline error
 */
export function isWorkflowAnalysisEventError(event) {
    return isTimelineErrorItem({
        type: analysisEventTimelineTypes[event?.type] || event?.type,
        error: event?.details?.error,
        endEvent: event,
    })
}

/**
 * Collects error items with their ancestor paths in rendered row order.
 *
 * @param {Array} items - A timeline tree
 * @returns {Array} - Error targets with item, parent IDs, and ordering metadata
 */
export function collectTimelineErrorTargets(items) {
    const targets = []
    let treeOrder = 0

    function visit(currentItems, parentIds) {
        for (const item of currentItems || []) {
            const currentTreeOrder = treeOrder
            treeOrder += 1

            if (isTimelineErrorItem(item)) {
                targets.push({
                    item,
                    itemId: item.id,
                    parentIds,
                    rowNumber: item.originalIndex ?? Number.MAX_SAFE_INTEGER,
                    treeOrder: currentTreeOrder,
                })
            }

            visit(item.children || [], [...parentIds, item.id])
        }
    }

    visit(items, [])

    return targets.sort((left, right) => {
        return (
            left.rowNumber - right.rowNumber || left.treeOrder - right.treeOrder
        )
    })
}

function searchTimelineValue(value, searchTerm) {
    if (value === null || value === undefined) return false
    if (typeof value !== 'object') {
        return String(value).toLowerCase().includes(searchTerm)
    }

    return Object.entries(value).some(([key, childValue]) => {
        return (
            key.toLowerCase().includes(searchTerm) ||
            searchTimelineValue(childValue, searchTerm)
        )
    })
}

/**
 * Filters a timeline tree while retaining the ancestor path to every match.
 *
 * @param {Array} items - A timeline tree
 * @param {string} searchTerm - Free-text search term
 * @param {string} eventTypeFilter - Exact event type filter
 * @returns {Array} - Filtered timeline tree
 */
export function filterTimelineTree(items, searchTerm, eventTypeFilter) {
    const normalizedSearchTerm = searchTerm.trim().toLowerCase()
    if (!normalizedSearchTerm && !eventTypeFilter) return items

    function filterItem(item) {
        const filteredChildren = (item.children || [])
            .map(filterItem)
            .filter(Boolean)
        const matchesSearch =
            !normalizedSearchTerm ||
            item.name?.toLowerCase().includes(normalizedSearchTerm) ||
            item.type?.toLowerCase().includes(normalizedSearchTerm) ||
            item.activityType?.toLowerCase().includes(normalizedSearchTerm) ||
            searchTimelineValue(item.args, normalizedSearchTerm) ||
            searchTimelineValue(item.kwargs, normalizedSearchTerm) ||
            searchTimelineValue(
                item.startEvent?.details,
                normalizedSearchTerm
            ) ||
            searchTimelineValue(item.endEvent?.details, normalizedSearchTerm) ||
            searchTimelineValue(item.result, normalizedSearchTerm)
        const matchesType = !eventTypeFilter || item.type === eventTypeFilter

        if ((matchesSearch && matchesType) || filteredChildren.length > 0) {
            return {
                ...item,
                children: filteredChildren,
            }
        }
        return null
    }

    return (items || []).map(filterItem).filter(Boolean)
}

function unwrapTypedValue(value) {
    if (
        value &&
        typeof value === 'object' &&
        !Array.isArray(value) &&
        Object.prototype.hasOwnProperty.call(value, 'value')
    ) {
        return value.value
    }
    return value
}

const patternHandlerTypes = [
    'Function',
    'FunctionOngoing',
    'FunctionEnded',
    'FunctionError',
]

/**
 * Extracts the useful state-machine context from the generated `handler`
 * function used by patterns.sequence.
 *
 * @param {Object} item - A timeline function item
 * @returns {Object|null} - Sequence context, or null for ordinary handlers
 */
export function getPatternHandlerContext(item) {
    if (
        !patternHandlerTypes.includes(item?.type) ||
        item.name !== 'handler' ||
        !Array.isArray(item.args)
    ) {
        return null
    }

    const context = item.args[0]
    if (
        !context ||
        typeof context !== 'object' ||
        typeof context.scenario !== 'string'
    ) {
        return null
    }

    const state = unwrapTypedValue(context.value)
    if (
        typeof state !== 'string' &&
        typeof state !== 'number' &&
        typeof state !== 'boolean'
    ) {
        return null
    }

    const metadata = {}
    if (Array.isArray(context.metadata)) {
        for (const entry of context.metadata) {
            const key = unwrapTypedValue(entry?.key)
            if (typeof key === 'string') {
                metadata[key] = unwrapTypedValue(entry?.value)
            }
        }
    }

    return {
        scenario: context.scenario,
        state,
        id: context.id,
        metadata,
    }
}
