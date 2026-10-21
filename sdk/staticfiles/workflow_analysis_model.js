// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

function isScriptSelectionActivity(activityType) {
    return (
        activityType?.includes('/get-script') ||
        activityType?.includes('/get-latest-script') ||
        activityType?.includes('/select_script_version')
    )
}

function addSource(sources, script, role) {
    if (!script || typeof script.name !== 'string') return
    if (typeof script.contents !== 'string') return

    sources.set(script.name, {
        id: script.id || '',
        name: script.name,
        contents: script.contents,
        contentsSHA256: script.contents_sha256 || '',
        role,
    })
}

export function buildSourceCatalog(analysisData) {
    const sources = new Map()
    if (!analysisData) return sources

    if (
        analysisData.script_name &&
        typeof analysisData.script_body === 'string'
    ) {
        addSource(
            sources,
            {
                id: analysisData.script_id,
                name: analysisData.script_name,
                contents: analysisData.script_body,
            },
            'root'
        )
    }

    for (const event of analysisData.events || []) {
        if (event.type !== 'ActivityComplete') continue

        const activityType = event.details?.activityType
        if (isScriptSelectionActivity(activityType)) {
            addSource(sources, event.details?.result?.Script, 'root')
        }

        if (!activityType?.endsWith('/resolve_dependency_scripts')) continue
        const dependencyScripts =
            event.details?.result?.DependencyScripts ||
            event.details?.result?.dependency_scripts
        for (const script of Object.values(dependencyScripts || {})) {
            addSource(sources, script, 'dependency')
        }
    }

    return sources
}

export function parseSourcePosition(position) {
    if (typeof position !== 'string') return null
    const match = position.match(/^(.*):(\d+):(\d+)$/)
    if (!match) return null

    const line = Number.parseInt(match[2], 10)
    const column = Number.parseInt(match[3], 10)
    if (!match[1] || line < 1 || column < 1) return null

    return {
        filename: match[1],
        line,
        column,
    }
}

export function findEventIndexBySequenceID(events, sequenceID) {
    return (events || []).findIndex(function matchesSequenceID(event) {
        return event.sequence_id === sequenceID
    })
}

export function buildWorkflowAnalysisRunURL(search, workflowID, runID) {
    const params = new URLSearchParams(search)
    params.set('workflow_id', workflowID)
    params.set('run_id', runID)
    return `/script/analysis?${params.toString()}`
}

function nodeHistoryActivityDetails(event) {
    const details = event.details?.args?.[0]
    if (!details || typeof details !== 'object') return null

    return {
        clusterID: details.ClusterID || details.cluster_id || '',
        eventType: details.EventType || details.event_type || '',
        hostname: details.Hostname || details.hostname || '',
        occurredAt: details.OccurredAt || details.occurred_at || '',
        runID: details.RunID || details.run_id || '',
        tags: details.Tags || details.tags || {},
        workflowID: details.WorkflowID || details.workflow_id || '',
    }
}

export function findNodeHistoryMarkers(events) {
    const completedActivitySequenceIDs = new Set()
    for (const event of events || []) {
        if (event.type !== 'ActivityComplete') continue
        if (event.details?.activityStartSequenceID) {
            completedActivitySequenceIDs.add(
                event.details.activityStartSequenceID
            )
        }
    }

    const markers = []
    for (const [eventIndex, event] of (events || []).entries()) {
        if (event.type !== 'ActivityStart') continue
        if (event.details?.activityType !== 'history/record') continue
        if (!completedActivitySequenceIDs.has(event.sequence_id)) continue

        const nodeHistory = nodeHistoryActivityDetails(event)
        if (!nodeHistory?.eventType) continue
        markers.push({
            eventIndex,
            sequenceID: event.sequence_id,
            ...nodeHistory,
        })
    }
    return markers
}

export function findAdjacentNodeHistoryEventIndex(
    markers,
    selectedEventIndex,
    direction
) {
    const orderedMarkers = direction < 0 ? [...markers].reverse() : markers
    const adjacentMarker = orderedMarkers.find(function isAdjacent(marker) {
        return direction < 0
            ? marker.eventIndex < selectedEventIndex
            : marker.eventIndex > selectedEventIndex
    })
    return adjacentMarker?.eventIndex ?? -1
}

export function findWorkflowRegistrationSourceLocation(
    sourceCatalog,
    workflowName
) {
    let rootSource = null
    for (const source of sourceCatalog.values()) {
        if (source.role === 'root') {
            rootSource = source
            break
        }
    }
    if (!rootSource) return null

    let fallbackLocation = null
    const lines = rootSource.contents.split('\n')
    for (let lineIndex = 0; lineIndex < lines.length; lineIndex += 1) {
        const line = lines[lineIndex]
        if (line.trimStart().startsWith('#')) continue

        const columnIndex = line.search(/\bregister_workflow\s*\(/)
        if (columnIndex < 0) continue

        const location = {
            filename: rootSource.name,
            line: lineIndex + 1,
            column: columnIndex + 1,
        }
        fallbackLocation ||= location
        if (!workflowName || line.includes(workflowName, columnIndex)) {
            return location
        }
    }

    return fallbackLocation
}

export function resolveEventSourceLocation(
    events,
    eventIndex,
    initialSourceLocation = null
) {
    if (
        !Array.isArray(events) ||
        eventIndex < 0 ||
        eventIndex >= events.length
    ) {
        return null
    }

    const eventsBySequenceID = new Map(
        events.map((event) => {
            return [event.sequence_id, event]
        })
    )
    const selectedEvent = events[eventIndex]
    let position = selectedEvent.details?.position

    if (
        !position &&
        (selectedEvent.type === 'FunctionReturn' ||
            selectedEvent.type === 'FunctionError')
    ) {
        const callEvent = eventsBySequenceID.get(
            selectedEvent.details?.functionCallSequenceID
        )
        position = callEvent?.details?.position
    }

    const selectedLocation = parseSourcePosition(position)
    if (selectedLocation) return selectedLocation

    for (let index = eventIndex - 1; index >= 0; index -= 1) {
        const event = events[index]
        if (event.type !== 'FunctionCall') continue
        const location = parseSourcePosition(event.details?.position)
        if (location) return location
    }

    return initialSourceLocation
}
