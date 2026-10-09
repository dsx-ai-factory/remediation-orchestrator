// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import ReactDOM from 'react-dom/client'
import { calculateTimelineMarkerPositions } from '../../ui/webcomponents/timeline_event'
import { RawWorkflowEventDetails } from './raw_workflow_event_details'
import { WorkflowTimelineApp } from './script_workflow_timeline'
import { ReadOnlyStarlarkEditor } from './read_only_starlark_editor'
import {
    assertWorkflowAnalysisHasEvents,
    buildWorkflowAnalysisDebugURL,
    parseUploadedWorkflowAnalysis,
    readWorkflowAnalysisResponse,
    WorkflowAnalysisEventsError,
} from './workflow_analysis_client.js'
import {
    formatWorkflowDuration,
    getWorkflowBadgeStatus,
    getWorkflowTimeRange,
    isWorkflowAnalysisEventError,
    normalizeWorkflowStatus,
} from './timeline_utils.js'
import {
    buildSourceCatalog,
    buildWorkflowAnalysisRunURL,
    findAdjacentNodeHistoryEventIndex,
    findEventIndexBySequenceID,
    findNodeHistoryMarkers,
    findWorkflowRegistrationSourceLocation,
    resolveEventSourceLocation,
} from './workflow_analysis_model.js'

function WorkflowAnalysisApp() {
    const [workflowID, setWorkflowID] = useState('')
    const [runID, setRunID] = useState('')
    const [analysisData, setAnalysisData] = useState(null)
    const [selectedEventIndex, setSelectedEventIndex] = useState(0)
    const [selectedSourceName, setSelectedSourceName] = useState('')
    const [showUploadPanel, setShowUploadPanel] = useState(false)
    const [rawJsonInput, setRawJsonInput] = useState('')
    const [uploadError, setUploadError] = useState('')
    const [isUploadedData, setIsUploadedData] = useState(false)
    const [isLoading, setIsLoading] = useState(true)
    const [error, setError] = useState(null)
    const [sliderMarkerWidth, setSliderMarkerWidth] = useState(0)
    const sliderMarkerTrackRef = useRef(null)

    useEffect(function readWorkflowIdentity() {
        const params = new URLSearchParams(window.location.search)
        const nextWorkflowID = params.get('workflow_id')
        if (!nextWorkflowID) {
            setError('workflow_id query parameter is missing.')
            setIsLoading(false)
            return
        }
        setIsUploadedData(false)
        setWorkflowID(nextWorkflowID)
        setRunID(params.get('run_id') || '')
    }, [])

    useEffect(
        function fetchAnalysisData() {
            if (!workflowID || isUploadedData) return
            const dataURL = buildWorkflowAnalysisDebugURL(workflowID, runID)

            setIsLoading(true)
            window.maestro
                .fetch(dataURL)
                .then(readWorkflowAnalysisResponse)
                .then(assertWorkflowAnalysisHasEvents)
                .then(function storeAnalysisData(data) {
                    setAnalysisData(data)
                    setSelectedEventIndex(0)
                    setError(null)
                })
                .catch(function reportAnalysisError(fetchError) {
                    setAnalysisData(null)
                    setError(fetchError.message)
                })
                .finally(function finishAnalysisRequest() {
                    setIsLoading(false)
                })
        },
        [isUploadedData, runID, workflowID]
    )

    const events = useMemo(
        function selectAnalysisEvents() {
            return analysisData?.events || []
        },
        [analysisData]
    )
    const selectedEvent = events[selectedEventIndex] || null
    const selectedSequenceID = selectedEvent?.sequence_id ?? null
    const errorEventIndexes = useMemo(
        function findErrorEventIndexes() {
            const indexes = []
            events.forEach(function collectErrorEventIndex(event, eventIndex) {
                if (isWorkflowAnalysisEventError(event)) {
                    indexes.push(eventIndex)
                }
            })
            return indexes
        },
        [events]
    )
    const selectedEventIsError = isWorkflowAnalysisEventError(selectedEvent)
    const nodeHistoryMarkers = useMemo(
        function collectNodeHistoryMarkers() {
            return findNodeHistoryMarkers(events)
        },
        [events]
    )
    const nodeHistoryMarkerPositions = useMemo(
        function calculateNodeHistoryMarkerPositions() {
            const rawPositions = nodeHistoryMarkers.map(
                function calculateRawMarkerPosition(marker) {
                    return events.length > 1
                        ? (marker.eventIndex / (events.length - 1)) * 100
                        : 0
                }
            )
            return calculateTimelineMarkerPositions(
                rawPositions,
                sliderMarkerWidth,
                24
            )
        },
        [events.length, nodeHistoryMarkers, sliderMarkerWidth]
    )
    const previousNodeHistoryEventIndex = findAdjacentNodeHistoryEventIndex(
        nodeHistoryMarkers,
        selectedEventIndex,
        -1
    )
    const nextNodeHistoryEventIndex = findAdjacentNodeHistoryEventIndex(
        nodeHistoryMarkers,
        selectedEventIndex,
        1
    )
    const workflowTimeRange = useMemo(
        function calculateWorkflowTimeRange() {
            if (!analysisData) return null
            return getWorkflowTimeRange(
                events,
                analysisData.workflow_start_time,
                analysisData.workflow_close_time
            )
        },
        [analysisData, events]
    )
    const workflowStatusLabel = normalizeWorkflowStatus(
        analysisData?.workflow_status
    )
    const executionInfo = analysisData?.workflow_execution_info || {}
    const activeRunID = isUploadedData ? runID : executionInfo.run_id || runID
    const previousRunID = isUploadedData
        ? ''
        : executionInfo.previous_run_id || ''
    const previousRunURL = previousRunID
        ? buildWorkflowAnalysisRunURL(
              window.location.search,
              workflowID,
              previousRunID
          )
        : ''
    const workflowLogsURL = useMemo(
        function findWorkflowLogsURL() {
            const workflowLogsEvent = events.find(
                function isWorkflowLogsEvent(event) {
                    return (
                        event.type === 'ActivityComplete' &&
                        event.details?.activityType?.includes(
                            'get_workflow_logs_url'
                        )
                    )
                }
            )
            return workflowLogsEvent?.details?.result?.WorkflowLogsURL || ''
        },
        [events]
    )
    const sourceCatalog = useMemo(
        function createSourceCatalog() {
            return buildSourceCatalog(analysisData)
        },
        [analysisData]
    )
    const registrationSourceLocation = useMemo(
        function findRegistrationSourceLocation() {
            return findWorkflowRegistrationSourceLocation(
                sourceCatalog,
                analysisData?.workflow_name
            )
        },
        [analysisData?.workflow_name, sourceCatalog]
    )
    const sourceLocation = useMemo(
        function findSourceLocation() {
            return resolveEventSourceLocation(
                events,
                selectedEventIndex,
                registrationSourceLocation
            )
        },
        [events, registrationSourceLocation, selectedEventIndex]
    )

    const rootSourceName = useMemo(
        function findRootSourceName() {
            for (const source of sourceCatalog.values()) {
                if (source.role === 'root') return source.name
            }
            return sourceCatalog.keys().next().value || ''
        },
        [sourceCatalog]
    )

    useEffect(
        function selectEventSource() {
            if (sourceLocation && sourceCatalog.has(sourceLocation.filename)) {
                setSelectedSourceName(sourceLocation.filename)
                return
            }
            setSelectedSourceName(function retainAvailableSource(current) {
                if (current && sourceCatalog.has(current)) return current
                return rootSourceName
            })
        },
        [rootSourceName, sourceCatalog, sourceLocation]
    )

    useEffect(
        function observeSliderMarkerWidth() {
            const markerTrack = sliderMarkerTrackRef.current
            if (!markerTrack) return

            function updateSliderMarkerWidth() {
                setSliderMarkerWidth(markerTrack.getBoundingClientRect().width)
            }

            updateSliderMarkerWidth()
            const resizeObserver = new ResizeObserver(updateSliderMarkerWidth)
            resizeObserver.observe(markerTrack)
            return function stopObservingSliderMarkerWidth() {
                resizeObserver.disconnect()
            }
        },
        [analysisData]
    )

    const selectEventIndex = useCallback(
        function selectEventIndex(eventIndex) {
            const nextSourceLocation = resolveEventSourceLocation(
                events,
                eventIndex,
                registrationSourceLocation
            )
            setSelectedEventIndex(eventIndex)
            if (
                nextSourceLocation &&
                sourceCatalog.has(nextSourceLocation.filename)
            ) {
                setSelectedSourceName(nextSourceLocation.filename)
            }
        },
        [events, registrationSourceLocation, sourceCatalog]
    )

    const handleTimelineSelection = useCallback(
        function handleTimelineSelection(sequenceID) {
            const eventIndex = findEventIndexBySequenceID(events, sequenceID)
            if (eventIndex >= 0) selectEventIndex(eventIndex)
        },
        [events, selectEventIndex]
    )

    function handleSliderChange(event) {
        selectEventIndex(Number.parseInt(event.target.value, 10))
    }

    function handlePreviousEvent() {
        selectEventIndex(selectedEventIndex - 1)
    }

    function handleNextEvent() {
        selectEventIndex(selectedEventIndex + 1)
    }

    function handlePreviousNodeHistoryEvent() {
        if (previousNodeHistoryEventIndex >= 0) {
            selectEventIndex(previousNodeHistoryEventIndex)
        }
    }

    function handleNextNodeHistoryEvent() {
        if (nextNodeHistoryEventIndex >= 0) {
            selectEventIndex(nextNodeHistoryEventIndex)
        }
    }

    function handleSliderKeyDown(event) {
        if (!event.altKey) return
        if (event.key === 'ArrowLeft' && previousNodeHistoryEventIndex >= 0) {
            event.preventDefault()
            selectEventIndex(previousNodeHistoryEventIndex)
        }
        if (event.key === 'ArrowRight' && nextNodeHistoryEventIndex >= 0) {
            event.preventDefault()
            selectEventIndex(nextNodeHistoryEventIndex)
        }
    }

    function handleSourceChange(event) {
        setSelectedSourceName(event.target.value)
    }

    function handleToggleUploadPanel() {
        setShowUploadPanel(function toggleUploadPanel(current) {
            return !current
        })
        setUploadError('')
    }

    function handleRawJsonInputChange(event) {
        setRawJsonInput(event.target.value)
        setUploadError('')
    }

    function handleClearUpload() {
        setRawJsonInput('')
        setUploadError('')
    }

    function handleUploadRawJson() {
        try {
            const uploadedAnalysisData = assertWorkflowAnalysisHasEvents(
                parseUploadedWorkflowAnalysis(rawJsonInput)
            )

            setIsUploadedData(true)
            setAnalysisData(uploadedAnalysisData)
            setSelectedEventIndex(0)
            setWorkflowID(uploadedAnalysisData.workflow_id || 'Uploaded Data')
            setRunID(uploadedAnalysisData.run_id || '')
            setRawJsonInput('')
            setUploadError('')
            setShowUploadPanel(false)
            setError(null)
            setIsLoading(false)
        } catch (uploadFailure) {
            const uploadMessage =
                uploadFailure instanceof WorkflowAnalysisEventsError
                    ? 'Uploaded JSON must contain a non-empty events array.'
                    : uploadFailure.message
            setUploadError(`Invalid JSON: ${uploadMessage}`)
        }
    }

    function handleCopyAnalysisJSON(event) {
        return window.maestro.copyToClipboard(
            JSON.stringify(analysisData, null, 2),
            { tooltipTrigger: event.currentTarget }
        )
    }

    function renderUploadPanel() {
        return (
            <section
                aria-labelledby="analysis-upload-heading"
                className="shrink-0"
                data-testid="analysis-upload-panel"
                id="analysis-upload-panel"
                nve-layout="column gap:md pad:lg align:horizontal-stretch"
            >
                <h2 id="analysis-upload-heading" nve-text="heading sm">
                    Upload Raw JSON
                </h2>
                <p nve-text="body sm muted">
                    Paste workflow analysis JSON. The JSON must contain an
                    events array and workflow timing information.
                </p>
                <nve-textarea
                    layout="vertical"
                    status={uploadError ? 'error' : undefined}
                    style={{ '--control-width': '100%' }}
                >
                    <label htmlFor="analysis-upload-json">
                        Raw workflow analysis JSON
                    </label>
                    <textarea
                        className="h-48 w-full resize-y"
                        data-testid="analysis-upload-json"
                        id="analysis-upload-json"
                        onChange={handleRawJsonInputChange}
                        placeholder='{"events": [...], "workflow_status": "COMPLETED", ...}'
                        value={rawJsonInput}
                    />
                </nve-textarea>
                {uploadError && (
                    <nve-alert-group status="danger">
                        <nve-alert data-testid="analysis-upload-error">
                            {uploadError}
                        </nve-alert>
                    </nve-alert-group>
                )}
                <div nve-layout="row gap:sm align:right">
                    <nve-button
                        data-testid="analysis-upload-clear"
                        onClick={handleClearUpload}
                    >
                        Clear
                    </nve-button>
                    <nve-button
                        data-testid="analysis-upload-load"
                        disabled={!rawJsonInput.trim()}
                        interaction="emphasis"
                        onClick={handleUploadRawJson}
                    >
                        Load Analysis
                    </nve-button>
                </div>
            </section>
        )
    }

    if (isLoading) {
        return (
            <main className="h-full flex items-center justify-center">
                <span nve-text="body">Loading Workflow Analysis...</span>
            </main>
        )
    }

    if (error || !analysisData) {
        return (
            <main className="min-h-screen">
                <header className="flex items-center justify-between gap-density-md px-density-lg py-density-md">
                    <div>
                        <h1 nve-text="heading">Workflow Analysis</h1>
                        {workflowID && (
                            <p
                                nve-text="body sm"
                                style={{ fontFamily: 'monospace' }}
                            >
                                {workflowID}
                                {runID ? `/${runID}` : ''}
                            </p>
                        )}
                    </div>
                    <a href="/indexer/workflow_runs" nve-text="link">
                        Back to Workflows
                    </a>
                </header>
                <section className="mx-auto max-w-5xl p-density-lg">
                    <nve-alert-group status="danger">
                        <nve-alert
                            data-testid="analysis-load-error"
                            role="alert"
                        >
                            <h2 nve-text="heading sm">
                                Live workflow analysis is unavailable
                            </h2>
                            <p>{error || 'No analysis data is available.'}</p>
                            <p>
                                Upload downloaded workflow analysis JSON to
                                continue with local analysis.
                            </p>
                        </nve-alert>
                    </nve-alert-group>
                    <div nve-layout="pad-top:lg">{renderUploadPanel()}</div>
                </section>
            </main>
        )
    }

    const selectedSource = sourceCatalog.get(selectedSourceName)
    const sourceUnavailable =
        sourceLocation && !sourceCatalog.has(sourceLocation.filename)
    const selectedSourceLine =
        selectedSource &&
        sourceLocation &&
        selectedSource.name === sourceLocation.filename
            ? sourceLocation.line
            : null
    const temporalUIBaseURL =
        document
            .getElementById('workflow-analysis-root')
            ?.getAttribute('data-temporal-ui-base-url') || ''

    return (
        <main className="h-screen flex flex-col overflow-hidden">
            <header className="flex shrink-0 items-center justify-between gap-density-md px-density-lg py-density-md">
                <div>
                    <h1 nve-text="heading">Workflow Analysis</h1>
                    <p
                        data-testid="workflow-identity"
                        nve-text="body sm"
                        style={{ fontFamily: 'monospace' }}
                    >
                        {workflowID}
                        {activeRunID ? `/${activeRunID}` : ''}
                    </p>
                </div>
                <nav
                    aria-label="Workflow analysis views"
                    className="flex flex-wrap items-center justify-end gap-density-sm"
                >
                    {workflowID && !isUploadedData && (
                        <temporal-button
                            data-testid="analysis-workflow-actions"
                            workflow-id={workflowID}
                            run-id={activeRunID}
                            grafana-base-path={workflowLogsURL}
                            temporal-ui-base-path={temporalUIBaseURL}
                        />
                    )}
                    {workflowStatusLabel && (
                        <nve-badge
                            data-testid="analysis-workflow-status"
                            prominence="emphasis"
                            status={getWorkflowBadgeStatus(
                                analysisData.workflow_status
                            )}
                        >
                            {workflowStatusLabel}
                        </nve-badge>
                    )}
                    {workflowTimeRange && (
                        <nve-badge
                            color="gray-slate"
                            data-testid="analysis-workflow-duration"
                        >
                            <span slot="prefix-icon">⏱️</span>
                            Duration:{' '}
                            {formatWorkflowDuration(
                                workflowTimeRange.end - workflowTimeRange.start
                            )}
                        </nve-badge>
                    )}
                    {previousRunURL && (
                        <nve-button container="flat" size="sm">
                            <a
                                aria-label={`Open prior workflow run ${previousRunID}`}
                                data-testid="analysis-previous-run"
                                href={previousRunURL}
                                title={`Run ID: ${previousRunID}`}
                            >
                                Open Prior Workflow Run
                            </a>
                        </nve-button>
                    )}
                    <nve-button
                        data-testid="analysis-copy-json"
                        onClick={handleCopyAnalysisJSON}
                        title="Copy raw workflow analysis JSON"
                    >
                        📋 Copy JSON
                    </nve-button>
                    <nve-button
                        aria-controls="analysis-upload-panel"
                        aria-expanded={showUploadPanel}
                        container={showUploadPanel ? 'default' : 'flat'}
                        data-testid="analysis-upload-toggle"
                        onClick={handleToggleUploadPanel}
                    >
                        {showUploadPanel ? '✕' : 'Upload JSON'}
                    </nve-button>
                    <nve-button container="flat">
                        <a
                            data-testid="analysis-back-link"
                            href="/indexer/workflow_runs"
                        >
                            Back to Workflows
                        </a>
                    </nve-button>
                </nav>
            </header>

            {showUploadPanel && renderUploadPanel()}

            <section
                aria-label="Workflow timeline"
                className="min-h-0 flex-1"
                data-testid="analysis-timeline"
            >
                <WorkflowTimelineApp
                    analysisData={analysisData}
                    embedded={true}
                    onSelectSequenceID={handleTimelineSelection}
                    selectedSequenceID={selectedSequenceID}
                    showDetails={true}
                />
            </section>

            <section className="flex items-center gap-density-md px-density-lg py-density-sm">
                <span nve-text="body sm medium">
                    Event {selectedEventIndex + 1} of {events.length}
                </span>
                <div
                    aria-label="Previous event navigation"
                    className="flex items-center gap-density-xs"
                    role="group"
                >
                    <nve-icon-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            selectedEventIndex === 0 ? 'true' : 'false'
                        }
                        aria-label="Select previous event"
                        container="flat"
                        data-testid="analysis-previous-event"
                        direction="left"
                        disabled={selectedEventIndex === 0}
                        icon-name="chevron"
                        onClick={handlePreviousEvent}
                        size="sm"
                        title="Previous event"
                        type="button"
                    ></nve-icon-button>
                    <nve-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            previousNodeHistoryEventIndex < 0 ? 'true' : 'false'
                        }
                        aria-label="Select previous node history event"
                        container="flat"
                        data-testid="analysis-previous-history-event"
                        disabled={previousNodeHistoryEventIndex < 0}
                        onClick={handlePreviousNodeHistoryEvent}
                        size="sm"
                        title="Previous node history event (Alt+Left Arrow)"
                        type="button"
                    >
                        <span aria-hidden="true">⌥</span>
                        <nve-icon
                            aria-hidden="true"
                            direction="left"
                            name="chevron"
                            size="sm"
                        ></nve-icon>
                    </nve-button>
                </div>
                <div className="relative min-w-0 flex-1">
                    <nve-range
                        className="block w-full"
                        layout="vertical-inline"
                        status={selectedEventIsError ? 'error' : undefined}
                        style={{ '--control-width': '100%' }}
                    >
                        <label
                            className="sr-only"
                            htmlFor="analysis-event-slider"
                        >
                            Selected workflow event
                        </label>
                        <input
                            aria-describedby="analysis-error-event-summary"
                            data-testid="analysis-event-slider"
                            id="analysis-event-slider"
                            max={events.length - 1}
                            min="0"
                            onChange={handleSliderChange}
                            onKeyDown={handleSliderKeyDown}
                            type="range"
                            value={selectedEventIndex}
                        />
                    </nve-range>
                    <div
                        className="pointer-events-none absolute inset-x-2 top-1/2 z-10 h-6 -translate-y-1/2"
                        data-testid="analysis-slider-markers"
                        ref={sliderMarkerTrackRef}
                    >
                        {errorEventIndexes.map(
                            function renderErrorMarker(eventIndex) {
                                const position =
                                    events.length > 1
                                        ? (eventIndex / (events.length - 1)) *
                                          100
                                        : 0
                                return (
                                    <button
                                        aria-label={`Jump to error event ${eventIndex + 1}`}
                                        className="group pointer-events-auto absolute top-0 h-full w-3 -translate-x-1/2 cursor-pointer rounded-sm focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-red-600"
                                        data-event-index={eventIndex}
                                        data-testid="analysis-error-marker"
                                        key={
                                            events[eventIndex]?.sequence_id ??
                                            eventIndex
                                        }
                                        onClick={function jumpToErrorEvent() {
                                            selectEventIndex(eventIndex)
                                        }}
                                        style={{ left: `${position}%` }}
                                        title={`Error event ${eventIndex + 1}`}
                                        type="button"
                                    >
                                        <span
                                            aria-hidden="true"
                                            className="absolute left-1/2 top-0 h-full w-1 -translate-x-1/2 rounded-sm bg-red-600 transition-all group-hover:w-2 group-focus-visible:w-2 dark:bg-red-500"
                                        />
                                    </button>
                                )
                            }
                        )}
                        {nodeHistoryMarkers.map(
                            function renderNodeHistoryMarker(
                                marker,
                                markerIndex
                            ) {
                                const position =
                                    nodeHistoryMarkerPositions[markerIndex]
                                const nodeLabel = marker.hostname
                                    ? ` for ${marker.hostname}`
                                    : ''
                                const markerTimestamp =
                                    marker.occurredAt ||
                                    events[marker.eventIndex]?.timing
                                        ?.timestamp ||
                                    ''
                                return (
                                    <nve-button
                                        aria-label={`Jump to node history ${marker.eventType}${nodeLabel}, event ${marker.eventIndex + 1}`}
                                        className="group pointer-events-auto absolute top-1/2 flex h-6 w-6 -translate-x-1/2 -translate-y-1/2 cursor-pointer items-center justify-center rounded-full focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2"
                                        container="flat"
                                        data-event-index={marker.eventIndex}
                                        data-event-type={marker.eventType}
                                        data-testid="analysis-node-history-marker"
                                        key={marker.sequenceID}
                                        onClick={function jumpToNodeHistoryEvent() {
                                            selectEventIndex(marker.eventIndex)
                                        }}
                                        size="sm"
                                        style={{
                                            '--height': '24px',
                                            '--min-width': '24px',
                                            '--padding': '0',
                                            '--width': '24px',
                                            left: `${position}%`,
                                        }}
                                        type="button"
                                    >
                                        <timeline-event
                                            data-testid="analysis-node-history-marker-renderer"
                                            event-type={marker.eventType}
                                            popover-trigger="hover"
                                            renderer="dot"
                                            timestamp={markerTimestamp}
                                        >
                                            {marker.hostname ? (
                                                <div>
                                                    Hostname: {marker.hostname}
                                                </div>
                                            ) : null}
                                            <div>
                                                Workflow event:{' '}
                                                {marker.eventIndex + 1}
                                            </div>
                                            {Object.entries(
                                                marker.tags || {}
                                            ).map(function renderHistoryTag([
                                                key,
                                                value,
                                            ]) {
                                                return (
                                                    <div key={key}>
                                                        {key}: {String(value)}
                                                    </div>
                                                )
                                            })}
                                        </timeline-event>
                                    </nve-button>
                                )
                            }
                        )}
                    </div>
                </div>
                <div
                    aria-label="Next event navigation"
                    className="flex items-center gap-density-xs"
                    role="group"
                >
                    <nve-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            nextNodeHistoryEventIndex < 0 ? 'true' : 'false'
                        }
                        aria-label="Select next node history event"
                        container="flat"
                        data-testid="analysis-next-history-event"
                        disabled={nextNodeHistoryEventIndex < 0}
                        onClick={handleNextNodeHistoryEvent}
                        size="sm"
                        title="Next node history event (Alt+Right Arrow)"
                        type="button"
                    >
                        <span aria-hidden="true">⌥</span>
                        <nve-icon
                            aria-hidden="true"
                            direction="right"
                            name="chevron"
                            size="sm"
                        ></nve-icon>
                    </nve-button>
                    <nve-icon-button
                        aria-controls="analysis-event-slider"
                        aria-disabled={
                            selectedEventIndex === events.length - 1
                                ? 'true'
                                : 'false'
                        }
                        aria-label="Select next event"
                        container="flat"
                        data-testid="analysis-next-event"
                        direction="right"
                        disabled={selectedEventIndex === events.length - 1}
                        icon-name="chevron"
                        onClick={handleNextEvent}
                        size="sm"
                        title="Next event"
                        type="button"
                    ></nve-icon-button>
                </div>
                <span className="sr-only" id="analysis-error-event-summary">
                    {errorEventIndexes.length} error events on this slider.
                    {nodeHistoryMarkers.length} node history events on this
                    slider.
                </span>
            </section>

            <section className="min-h-0 flex-1 flex">
                <div className="w-2/3 min-w-0 flex flex-col p-density-md">
                    <div className="flex items-center justify-between gap-density-md mb-density-sm">
                        <h2 nve-text="heading sm">Script Source</h2>
                        <div className="flex items-center gap-density-sm">
                            <span
                                data-testid="analysis-source-language"
                                nve-text="body sm muted"
                                title="The source uses Starlark syntax, highlighted with the Python grammar. Hover over built-ins and module members for documentation."
                            >
                                Starlark
                            </span>
                            <a
                                data-testid="analysis-source-documentation"
                                href="/docs"
                                nve-text="link"
                            >
                                Documentation
                            </a>
                            <nve-select layout="horizontal-inline" fit-content>
                                <label htmlFor="analysis-source-select">
                                    Source
                                </label>
                                <select
                                    data-testid="analysis-source-select"
                                    id="analysis-source-select"
                                    onChange={handleSourceChange}
                                    value={selectedSourceName}
                                >
                                    {[...sourceCatalog.values()].map(
                                        function renderSourceOption(source) {
                                            return (
                                                <option
                                                    key={source.name}
                                                    value={source.name}
                                                >
                                                    {source.name}
                                                    {source.role === 'root'
                                                        ? ' (root)'
                                                        : ''}
                                                </option>
                                            )
                                        }
                                    )}
                                </select>
                            </nve-select>
                            <span
                                data-testid="analysis-source-line"
                                nve-text="body sm"
                                style={{ fontFamily: 'monospace' }}
                                title={
                                    selectedSourceLine === null
                                        ? 'The selected event has no source line.'
                                        : `Selected source line ${selectedSourceLine}`
                                }
                            >
                                Line {selectedSourceLine ?? '\u2014'}
                            </span>
                        </div>
                    </div>
                    {sourceUnavailable && (
                        <nve-alert-group status="warning">
                            <nve-alert role="status">
                                Source unavailable: {sourceLocation.filename}
                            </nve-alert>
                        </nve-alert-group>
                    )}
                    <div
                        className="min-h-0 flex-1"
                        data-testid="analysis-source-editor"
                    >
                        <ReadOnlyStarlarkEditor
                            content={selectedSource?.contents || ''}
                            lineNumber={selectedSourceLine}
                            testId="analysis-source-monaco"
                        />
                    </div>
                </div>

                <aside
                    className="w-1/3 min-w-0 overflow-y-auto p-density-md"
                    aria-label="Selected event details"
                >
                    <h2 nve-text="heading sm">Event Details</h2>
                    <RawWorkflowEventDetails event={selectedEvent} />
                </aside>
            </section>
        </main>
    )
}

const rootElement = document.getElementById('workflow-analysis-root')
if (!rootElement) {
    throw new Error('workflow-analysis-root element is missing')
}
const root = ReactDOM.createRoot(rootElement)
root.render(<WorkflowAnalysisApp />)
