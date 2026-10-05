// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { getWorkflowTimeRange, isWorkflowRunning } from './timeline_utils.js'

function tryParseMultilineJsonLogOutput(logOutput) {
    const lines = logOutput.split('\n')
    const logLines = lines.map(function parseLogLine(line) {
        try {
            const jsonLine = JSON.parse(line)
            return `[${jsonLine.level}] ${jsonLine.msg}`
        } catch (error) {
            return line
        }
    })
    return logLines.join('\n')
}

// Build hierarchical timeline structure from flat events, combining call/return pairs.
export function buildTimelineTree(events, workflowStartTime, workflowEndTime) {
    if (!events || events.length === 0) {
        return {
            items: [],
            timeRange: { start: Date.now(), end: Date.now() + 1000 },
        }
    }

    const { start: minTime, end: maxTime } = getWorkflowTimeRange(
        events,
        workflowStartTime,
        workflowEndTime
    )
    const workflowIsRunning = isWorkflowRunning(workflowEndTime)

    const functionCallItems = new Map()
    const activityItems = new Map()
    const childWorkflowItems = new Map()
    const rootItems = []

    let originalIndexCounter = 0

    const functionStack = []

    for (const event of events) {
        if (event.type === 'OnFailureHandlerStarted') {
            const failureTime = event.timing?.timestamp
                ? new Date(event.timing.timestamp).getTime()
                : event.details?.timestamp
                  ? new Date(event.details.timestamp).getTime()
                  : null

            if (functionStack.length > 0) {
                const failedFunc = functionStack.pop()
                failedFunc.error = event.details?.error
                failedFunc.type = 'FunctionError'

                for (const call of functionStack) {
                    call.ended = true
                    call.type = 'FunctionEnded'
                }
                functionStack.length = 0
            }

            const failureItem = {
                id: `failure-${event.sequence_id}`,
                type: 'OnFailureHandlerStarted',
                name: `On Failure`,
                startEvent: event,
                startTime: failureTime,
                endTime: maxTime,
                duration: null,
                level: 0,
                error: event.details?.error,
                errorHistory: event.details?.errorHistory,
                attempt: event.details?.attempt,
                bailoutTime: event.details?.bailoutTime,
                originalIndex: ++originalIndexCounter,
                children: [],
                collapsed: true,
            }
            rootItems.push(failureItem)
            continue
        }

        if (event.type === 'FunctionCall') {
            const functionItem = {
                id: `function-${event.sequence_id}`,
                type: 'Function',
                name: event.details?.functionName || 'Function',
                startEvent: event,
                endEvent: null,
                children: [],
                collapsed: (function determineInitialCollapsedState() {
                    const functionName = event.details?.functionName
                    if (functionName?.startsWith('runbooks.triage_')) {
                        return false
                    }
                    return (
                        functionName?.includes('execute_runbook') ||
                        functionName?.startsWith('runbooks.') ||
                        false
                    )
                })(),
                startTime: (function findFunctionStartTime() {
                    const timingTimestamp = event.timing?.timestamp
                        ? new Date(event.timing.timestamp).getTime()
                        : null
                    const detailsTimestamp = event.details?.timestamp
                        ? new Date(event.details.timestamp).getTime()
                        : null
                    return timingTimestamp || detailsTimestamp
                })(),
                endTime: null,
                duration: null,
                level: functionStack.length,
                args: event.details?.args,
                kwargs: event.details?.kwargs,
                position: event.details?.position,
                originalIndex: ++originalIndexCounter,
                error: null,
                ended: false,
            }

            functionCallItems.set(event.sequence_id, functionItem)

            const parent =
                functionStack.length > 0
                    ? functionStack[functionStack.length - 1]
                    : null
            if (parent) {
                parent.children.push(functionItem)
            } else {
                rootItems.push(functionItem)
            }

            functionStack.push(functionItem)
        } else if (event.type === 'FunctionReturn') {
            const callSequenceId = event.details?.functionCallSequenceID
            if (callSequenceId && functionCallItems.has(callSequenceId)) {
                const functionItem = functionCallItems.get(callSequenceId)
                functionItem.endEvent = event
                functionItem.endTime = event.timing?.timestamp
                    ? new Date(event.timing.timestamp).getTime()
                    : event.details?.timestamp
                      ? new Date(event.details.timestamp).getTime()
                      : null
                functionItem.returnValue = event.details?.result

                if (functionItem.startTime && functionItem.endTime) {
                    functionItem.duration =
                        functionItem.endTime - functionItem.startTime
                }

                if (
                    functionStack.length > 0 &&
                    functionStack[functionStack.length - 1] === functionItem
                ) {
                    functionStack.pop()
                }
            }
        } else if (event.type === 'FunctionError') {
            const callSequenceId = event.details?.functionCallSequenceID
            if (callSequenceId && functionCallItems.has(callSequenceId)) {
                const functionItem = functionCallItems.get(callSequenceId)
                functionItem.endEvent = event
                functionItem.endTime = event.timing?.timestamp
                    ? new Date(event.timing.timestamp).getTime()
                    : event.details?.timestamp
                      ? new Date(event.details.timestamp).getTime()
                      : null
                functionItem.error = event.details?.error
                functionItem.type = 'FunctionError'

                if (functionItem.startTime && functionItem.endTime) {
                    functionItem.duration =
                        functionItem.endTime - functionItem.startTime
                }

                if (
                    functionStack.length > 0 &&
                    functionStack[functionStack.length - 1] === functionItem
                ) {
                    functionStack.pop()
                }
            }
        } else if (
            event.type === 'Activity' ||
            event.type === 'ActivityStart'
        ) {
            const startTime = event.timing?.timestamp
                ? new Date(event.timing.timestamp).getTime()
                : event.details?.timestamp
                  ? new Date(event.details.timestamp).getTime()
                  : null

            const activityItem = {
                id: `activity-${event.sequence_id}`,
                type: 'Activity',
                name:
                    event.details?.name ||
                    event.details?.activityType?.split('/').pop() ||
                    'Activity',
                activityType: event.details?.activityType,
                startEvent: event,
                endEvent: null,
                children: [],
                collapsed: false,
                startTime,
                endTime: null,
                duration: null,
                level: functionStack.length,
                input: event.details?.input,
                result: event.details?.result,
                args: event.details?.args,
                originalIndex: ++originalIndexCounter,
            }

            activityItems.set(event.sequence_id, activityItem)

            const parent =
                functionStack.length > 0
                    ? functionStack[functionStack.length - 1]
                    : null
            if (parent) {
                parent.children.push(activityItem)
            } else {
                rootItems.push(activityItem)
            }
        } else if (
            event.type === 'ActivityComplete' ||
            event.type === 'ActivityFail'
        ) {
            const startSequenceId = event.details?.activityStartSequenceID

            let activityItem = null
            if (startSequenceId && activityItems.has(startSequenceId)) {
                activityItem = activityItems.get(startSequenceId)
            } else {
                const activityType = event.details?.activityType
                if (activityType) {
                    for (const item of activityItems.values()) {
                        if (
                            item.activityType === activityType &&
                            !item.endEvent
                        ) {
                            activityItem = item
                            break
                        }
                    }
                }
            }

            if (activityItem) {
                activityItem.endEvent = event
                activityItem.endTime = event.timing?.timestamp
                    ? new Date(event.timing.timestamp).getTime()
                    : event.details?.timestamp
                      ? new Date(event.details.timestamp).getTime()
                      : null
                activityItem.success = event.type === 'ActivityComplete'
                activityItem.result = event.details?.result
                activityItem.error = event.details?.error

                if (activityItem.startTime && activityItem.endTime) {
                    activityItem.duration =
                        activityItem.endTime - activityItem.startTime
                }
                if (
                    (event.details?.activityType === 'shoreline/execute_op' ||
                        event.details?.activityType ===
                            'shoreline/check_op_status') &&
                    event.details?.result
                ) {
                    if (
                        event.details.result.output?.linux_cmd[0]
                            .exit_status !== 0
                    ) {
                        if (
                            event.details?.result?.output?.linux_cmd[0].error
                                .type === 'OK'
                        ) {
                            activityItem.error = tryParseMultilineJsonLogOutput(
                                event.details?.result?.output?.linux_cmd[0]
                                    .stderr
                            )
                        } else {
                            activityItem.error =
                                event.details?.result?.output?.linux_cmd[0].error
                        }
                    }
                }

                activityItem.type = activityItem.success
                    ? 'Activity'
                    : 'ActivityFailed'
            }
        } else if (event.type === 'ChildWorkflowStart') {
            const childWorkflowItem = {
                id: `child-workflow-${event.sequence_id}`,
                type: 'ChildWorkflow',
                name:
                    event.details?.workflowType ||
                    event.details?.workflowName ||
                    'Child Workflow',
                startEvent: event,
                endEvent: null,
                children: [],
                collapsed: false,
                startTime: event.timing?.timestamp
                    ? new Date(event.timing.timestamp).getTime()
                    : null,
                endTime: null,
                duration: null,
                level: functionStack.length,
                workflowType: event.details?.workflowType,
                workflowID: event.details?.workflowId,
                runID: event.details?.runId,
                parentActivitySequenceID:
                    event.details?.parentActivitySequenceID,
                originalIndex: ++originalIndexCounter,
                childWorkflowLink: event.details?.workflowId
                    ? {
                          workflowID: event.details.workflowId,
                          runID: event.details?.runId || null,
                      }
                    : null,
            }

            childWorkflowItems.set(event.sequence_id, childWorkflowItem)

            let attachedToParent = false
            if (
                event.details?.parentActivitySequenceID &&
                activityItems.has(event.details.parentActivitySequenceID)
            ) {
                const parentActivity = activityItems.get(
                    event.details.parentActivitySequenceID
                )
                parentActivity.children = parentActivity.children || []
                parentActivity.children.push(childWorkflowItem)
                attachedToParent = true
            }

            if (!attachedToParent && functionStack.length > 0) {
                const parentFunction = functionStack[functionStack.length - 1]
                parentFunction.children = parentFunction.children || []
                parentFunction.children.push(childWorkflowItem)
                attachedToParent = true
            }

            if (!attachedToParent) {
                rootItems.push(childWorkflowItem)
            }
        } else if (
            event.type === 'ChildWorkflowComplete' ||
            event.type === 'ChildWorkflowFail'
        ) {
            const startSequenceId = event.details?.childWorkflowStartSequenceID
            const childWorkflowItem = childWorkflowItems.get(startSequenceId)

            if (childWorkflowItem) {
                childWorkflowItem.endEvent = event
                childWorkflowItem.endTime = event.timing?.timestamp
                    ? new Date(event.timing.timestamp).getTime()
                    : null
                childWorkflowItem.success =
                    event.type === 'ChildWorkflowComplete'
                childWorkflowItem.result = event.details?.result
                childWorkflowItem.error = event.details?.error
                childWorkflowItem.workflowID =
                    event.details?.workflowId || childWorkflowItem.workflowID
                childWorkflowItem.runID =
                    event.details?.runId || childWorkflowItem.runID

                if (childWorkflowItem.startTime && childWorkflowItem.endTime) {
                    childWorkflowItem.duration =
                        childWorkflowItem.endTime - childWorkflowItem.startTime
                }

                childWorkflowItem.type = childWorkflowItem.success
                    ? 'ChildWorkflow'
                    : 'ChildWorkflowFailed'

                if (!childWorkflowItem.childWorkflowLink) {
                    if (
                        childWorkflowItem.workflowID ||
                        event.details?.workflowId
                    ) {
                        childWorkflowItem.childWorkflowLink = {
                            workflowID:
                                childWorkflowItem.workflowID ||
                                event.details?.workflowId,
                            runID:
                                childWorkflowItem.runID ||
                                event.details?.runId ||
                                null,
                        }
                    }
                } else {
                    if (
                        event.details?.workflowId &&
                        !childWorkflowItem.childWorkflowLink.workflowID
                    ) {
                        childWorkflowItem.childWorkflowLink.workflowID =
                            event.details.workflowId
                    }
                    if (event.details?.runId) {
                        childWorkflowItem.childWorkflowLink.runID =
                            event.details.runId
                    }
                }
            } else {
                console.warn(
                    'No matching ChildWorkflowStart found for:',
                    event.details?.workflowType,
                    event.type
                )
            }
        }
    }

    function ensureTiming(item) {
        if (item.children) {
            item.children.forEach(ensureTiming)
        }

        if (
            item.type === 'Function' ||
            item.type === 'FunctionError' ||
            item.type === 'FunctionEnded' ||
            item.type === 'FunctionOngoing'
        ) {
            if (item.startTime && !item.endTime) {
                item.endTime = maxTime
                item.duration = item.endTime - item.startTime
                item.incomplete = true
                if (workflowIsRunning && item.type === 'Function') {
                    item.type = 'FunctionOngoing'
                    item.ongoing = true
                    item.displayEndTime = null
                } else if (!workflowIsRunning && item.type === 'Function') {
                    item.type = 'FunctionEnded'
                }
            }
        }

        if (item.type.startsWith('Activity')) {
            if (item.startTime && !item.endTime) {
                item.endTime = maxTime
                item.duration = item.endTime - item.startTime
                item.type = 'ActivityIncomplete'
            }
        }

        if (
            item.type === 'ChildWorkflow' ||
            item.type === 'ChildWorkflowFailed' ||
            item.type === 'ChildWorkflowIncomplete'
        ) {
            if (item.startTime && !item.endTime) {
                item.endTime = maxTime
                item.duration = item.endTime - item.startTime
                item.type = 'ChildWorkflowIncomplete'
                item.incomplete = true
            }
        }
    }

    rootItems.forEach(ensureTiming)

    for (const item of functionStack) {
        item.incomplete = true
        if (workflowIsRunning) {
            item.type = 'FunctionOngoing'
            item.ongoing = true
        } else {
            item.type = 'FunctionEnded'
        }
    }

    function groupConsecutiveFunctions(items) {
        const grouped = []
        let index = 0

        while (index < items.length) {
            const item = items[index]

            if (item.children && item.children.length > 0) {
                item.children = groupConsecutiveFunctions(item.children)
            }

            const isFunctionType =
                item.type === 'Function' ||
                item.type === 'FunctionEnded' ||
                item.type === 'FunctionError' ||
                item.type === 'FunctionOngoing'

            const isActivityType =
                item.type === 'Activity' ||
                item.type === 'ActivityFailed' ||
                item.type === 'ActivityIncomplete'

            const isGroupable =
                (isFunctionType || isActivityType) &&
                item.children.length === 0 &&
                item.duration !== null &&
                item.duration < 500

            if (isGroupable) {
                const groupStart = index
                const functionName = item.name

                while (index < items.length) {
                    const currentItem = items[index]
                    const isCurrentFunctionType =
                        currentItem.type === 'Function' ||
                        currentItem.type === 'FunctionEnded' ||
                        currentItem.type === 'FunctionError' ||
                        currentItem.type === 'FunctionOngoing'

                    const isCurrentActivityType =
                        currentItem.type === 'Activity' ||
                        currentItem.type === 'ActivityFailed' ||
                        currentItem.type === 'ActivityIncomplete'

                    if (
                        (isCurrentFunctionType || isCurrentActivityType) &&
                        currentItem.name === functionName &&
                        currentItem.children.length === 0 &&
                        currentItem.duration !== null &&
                        currentItem.duration < 500
                    ) {
                        index++
                    } else {
                        break
                    }
                }

                const count = index - groupStart

                if (count > 1) {
                    const groupedItems = items.slice(groupStart, index)
                    const groupItem = {
                        id: `group-${item.id}`,
                        type: 'FunctionGroup',
                        name: `${functionName} × ${count}`,
                        startTime: groupedItems[0].startTime,
                        endTime: groupedItems[groupedItems.length - 1].endTime,
                        duration:
                            groupedItems[groupedItems.length - 1].endTime -
                            groupedItems[0].startTime,
                        level: item.level,
                        children: groupedItems,
                        collapsed: true,
                        originalIndex: item.originalIndex,
                        groupCount: count,
                        groupName: functionName,
                    }
                    grouped.push(groupItem)
                } else {
                    grouped.push(item)
                }
            } else {
                grouped.push(item)
                index++
            }
        }

        return grouped
    }

    const groupedRootItems = groupConsecutiveFunctions(rootItems)

    return {
        items: groupedRootItems,
        timeRange: { start: minTime, end: maxTime },
    }
}
