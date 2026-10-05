// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import React, { useState, useEffect, useCallback } from 'react'
import ReactDOM from 'react-dom/client'
import { RawWorkflowEventDetails } from './raw_workflow_event_details'
import { ReadOnlyStarlarkEditor } from './read_only_starlark_editor'
import {
    assertWorkflowAnalysisHasEvents,
    buildWorkflowAnalysisDebugURL,
    readWorkflowAnalysisResponse,
} from './workflow_analysis_client.js'
import { normalizeWorkflowStatus } from './timeline_utils.js'

// --- Helper Functions/Constants ---

const formatTimestamp = (isoString) => {
    if (!isoString) return ''
    try {
        const date = new Date(isoString)
        return date.toLocaleString() // More detailed timestamp for debugging
    } catch (e) {
        console.warn('Error formatting timestamp:', isoString, e)
        return ''
    }
}

// Status colors map for visual indicators
const statusColors = {
    RUNNING: {
        bg: 'bg-blue-100 dark:bg-blue-900/30',
        text: 'text-blue-800 dark:text-blue-200',
        border: 'border-blue-300 dark:border-blue-700',
    },
    COMPLETED: {
        bg: 'bg-green-100 dark:bg-green-900/30',
        text: 'text-green-800 dark:text-green-200',
        border: 'border-green-300 dark:border-green-700',
    },
    FAILED: {
        bg: 'bg-red-100 dark:bg-red-900/30',
        text: 'text-red-800 dark:text-red-200',
        border: 'border-red-300 dark:border-red-700',
    },
    TIMED_OUT: {
        bg: 'bg-yellow-100 dark:bg-yellow-900/30',
        text: 'text-yellow-800 dark:text-yellow-200',
        border: 'border-yellow-300 dark:border-yellow-700',
    },
    CANCELED: {
        bg: 'bg-gray-100 dark:bg-gray-800',
        text: 'text-gray-800 dark:text-gray-200',
        border: 'border-gray-300 dark:border-gray-700',
    },
    TERMINATED: {
        bg: 'bg-gray-100 dark:bg-gray-800',
        text: 'text-gray-800 dark:text-gray-200',
        border: 'border-gray-300 dark:border-gray-700',
    },
    // Default styling if status is unknown
    default: {
        bg: 'bg-gray-100 dark:bg-gray-800',
        text: 'text-gray-800 dark:text-gray-200',
        border: 'border-gray-300 dark:border-gray-700',
    },
}

function sourceLineFromFunctionCall(event) {
    const positionParts = (event?.details?.position || '').split(':')
    if (positionParts.length < 2) return null

    const lineNumber = Number.parseInt(positionParts[1], 10)
    return lineNumber > 0 ? lineNumber : null
}

// Workflow Status Banner Component
const WorkflowStatusBanner = React.memo(({ workflowData, onRefresh }) => {
    if (!workflowData || !workflowData.workflow_status) return null

    const {
        workflow_status,
        workflow_start_time,
        workflow_close_time,
        workflow_execution_info,
    } = workflowData
    const normalizedWorkflowStatus = normalizeWorkflowStatus(workflow_status)
    const colorSet =
        statusColors[normalizedWorkflowStatus] || statusColors.default
    const isRunning = normalizedWorkflowStatus === 'RUNNING'

    return (
        <div
            className={`p-density-md rounded-md ${colorSet.bg} ${colorSet.border} border ${colorSet.text}`}
        >
            <div className="flex items-center justify-between mb-density-sm">
                <div className="flex items-center">
                    <span className="font-medium mr-density-sm">Status:</span>
                    <span
                        className={`font-bold px-density-sm py-density-xs rounded-md ${isRunning ? 'animate-pulse' : ''} ${isRunning ? 'bg-blue-200 dark:bg-blue-800 text-blue-800 dark:text-blue-200' : ''}`}
                    >
                        {normalizedWorkflowStatus}
                    </span>
                    {workflow_execution_info?.message && (
                        <span className="text-xs ml-density-sm opacity-75">
                            {workflow_execution_info.message}
                        </span>
                    )}
                </div>
                {isRunning && (
                    <button
                        onClick={onRefresh}
                        className="px-density-md py-density-sm bg-blue-100 hover:bg-blue-200 dark:bg-blue-800 dark:hover:bg-blue-700 text-blue-800 dark:text-blue-200 text-sm font-medium rounded-md transition-colors flex items-center"
                    >
                        <span className="mr-xs">Refresh Analysis</span>
                        <svg
                            xmlns="http://www.w3.org/2000/svg"
                            className="h-4 w-4"
                            fill="none"
                            viewBox="0 0 24 24"
                            stroke="currentColor"
                        >
                            <path
                                strokeLinecap="round"
                                strokeLinejoin="round"
                                strokeWidth={2}
                                d="M4 4v5h.582m15.356 2A8.001 8.001 0 004.582 9m0 0H9m11 11v-5h-.581m0 0a8.003 8.003 0 01-15.357-2m15.357 2H15"
                            />
                        </svg>
                    </button>
                )}
            </div>
            <div className="text-xs grid grid-cols-1 md:grid-cols-3 gap-density-md">
                {workflow_start_time && (
                    <div className="flex items-center">
                        <span className="font-medium mr-xs">Started:</span>
                        <span className="font-mono bg-gray-100 dark:bg-gray-700 px-density-xs py-density-xs rounded">
                            {formatTimestamp(workflow_start_time)}
                        </span>
                    </div>
                )}
                {workflow_close_time && (
                    <div className="flex items-center">
                        <span className="font-medium mr-xs">Completed:</span>
                        <span className="font-mono bg-gray-100 dark:bg-gray-700 px-density-xs py-density-xs rounded">
                            {formatTimestamp(workflow_close_time)}
                        </span>
                    </div>
                )}
                {workflow_execution_info?.type && (
                    <div className="flex items-center">
                        <span className="font-medium mr-xs">Type:</span>
                        <span className="font-mono bg-gray-100 dark:bg-gray-700 px-density-xs py-density-xs rounded">
                            {workflow_execution_info.type}
                        </span>
                    </div>
                )}
            </div>
        </div>
    )
})

// Main Workflow Debug Application Component
function WorkflowDebugApp() {
    const [workflowID, setWorkflowID] = useState('')
    const [runID, setRunID] = useState('')
    const [analysisData, setAnalysisData] = useState(null)
    const [scriptName, setScriptName] = useState('')
    const [scriptContent, setScriptContent] = useState('')
    const [currentEventIndex, setCurrentEventIndex] = useState(0)
    const [isLoading, setIsLoading] = useState(true)
    const [error, setError] = useState(null)
    const [lastFunctionCallEvent, setLastFunctionCallEvent] = useState(null)
    const [shouldRevealSelectedLine, setShouldRevealSelectedLine] =
        useState(false)
    const [isRefreshing, setIsRefreshing] = useState(false)
    const [temporalUIBaseURL, setTemporalUIBaseURL] = useState('')
    const [workflowLogsURL, setWorkflowLogsURL] = useState('')
    const [theme, setTheme] = useState(
        localStorage.getItem('editor-theme') ||
            localStorage.getItem('repl-theme') ||
            'github'
    ) // TODO:(andlee) remove repl-theme once we've migrated to editor-theme

    // Extract workflowID and runID from URL query parameters
    useEffect(() => {
        const params = new URLSearchParams(window.location.search)
        const wfID = params.get('workflow_id')
        const rID = params.get('run_id') || '' // runID is optional
        if (!wfID) {
            setError('workflow_id query parameter is missing.')
            setIsLoading(false)
            return
        }
        setWorkflowID(wfID)
        setRunID(rID)

        // Get Temporal UI base URL from data attribute
        const rootElement = document.getElementById('workflow-debug-root')
        if (rootElement) {
            const baseURL = rootElement.getAttribute(
                'data-temporal-ui-base-url'
            )
            setTemporalUIBaseURL(baseURL || '')
        }
    }, [])

    // Fetch analysis data (includes workflow status)
    const fetchAnalysisData = useCallback(() => {
        if (!workflowID) return

        setIsLoading((prev) => {
            return prev || isRefreshing
        })
        setError(null)

        const dataUrl = buildWorkflowAnalysisDebugURL(workflowID, runID)

        window.maestro
            .fetch(dataUrl)
            .then(readWorkflowAnalysisResponse)
            .then(assertWorkflowAnalysisHasEvents)
            .then((data) => {
                setAnalysisData(data)

                // Attempt to find script content from activity completion
                const scriptEvent = data.events.find((event) => {
                    return (
                        event.type === 'ActivityComplete' &&
                        event.details &&
                        (event.details.activityType?.includes('/get-script') ||
                            event.details.activityType?.includes(
                                '/get-latest-script'
                            ) ||
                            event.details.activityType?.includes(
                                '/select_script_version'
                            )) &&
                        event.details.result?.Script?.contents
                    )
                })

                if (scriptEvent) {
                    setScriptContent(scriptEvent.details.result.Script.contents)
                    setScriptName(scriptEvent.details.result.Script.name)
                } else {
                    console.warn(
                        'Could not find script content in analysis data.'
                    )
                    setScriptContent(
                        '# Script content not found in analysis data'
                    )
                }

                // Attempt to find workflow logs URL from activity completion
                const workflowLogsEvent = data.events.find((event) => {
                    return (
                        event.type === 'ActivityComplete' &&
                        event.details &&
                        event.details.activityType?.includes(
                            'get_workflow_logs_url'
                        )
                    )
                })

                if (workflowLogsEvent) {
                    setWorkflowLogsURL(
                        workflowLogsEvent.details.result.WorkflowLogsURL
                    )
                } else {
                    console.warn(
                        'Could not find workflow logs URL in analysis data.'
                    )
                }

                // Pre-populate so the first FunctionCall is highlighted on load;
                // CodeEditor suppresses the scroll on that initial set.
                if (!isRefreshing) {
                    setCurrentEventIndex(0)
                    const firstCall = data.events.find((e) => {
                        return e.type === 'FunctionCall'
                    })
                    setLastFunctionCallEvent(firstCall || null)
                    setShouldRevealSelectedLine(false)
                }
                setError(null)
            })
            .catch((err) => {
                console.error(
                    'Error fetching or processing analysis data:',
                    err
                )
                setError(`Failed to load workflow analysis: ${err.message}`)
                setAnalysisData(null)
                setScriptContent('')
            })
            .finally(() => {
                setIsLoading(false)
                setIsRefreshing(false)
            })
    }, [workflowID, runID, isRefreshing])

    // Initial fetch on mount
    useEffect(() => {
        if (workflowID) {
            fetchAnalysisData()
        }
    }, [workflowID, runID, fetchAnalysisData])

    // Set up auto-refresh for running workflows
    useEffect(() => {
        // Only set up auto-refresh if the workflow is running
        if (
            normalizeWorkflowStatus(analysisData?.workflow_status) === 'RUNNING'
        ) {
            const refreshInterval = setInterval(() => {
                setIsRefreshing(true)
                fetchAnalysisData()
            }, 30000) // Refresh every 30 seconds if workflow is running

            return () => {
                return clearInterval(refreshInterval)
            } // Cleanup on unmount or status change
        }
    }, [analysisData?.workflow_status, fetchAnalysisData])

    const handleRefresh = () => {
        setIsRefreshing(true)
        fetchAnalysisData()
    }

    const handleSliderChange = (event) => {
        const newIndex = parseInt(event.target.value, 10)
        setCurrentEventIndex(newIndex)
        const currentEvent = analysisData?.events[newIndex]
        // Spread to force a new reference so the highlight effect re-runs even
        // when the slider lands on the same FunctionCall (pre-populated on mount).
        if (currentEvent?.type === 'FunctionCall') {
            setLastFunctionCallEvent({ ...currentEvent })
            setShouldRevealSelectedLine(true)
        }
    }

    // Render loading state
    if (isLoading && !isRefreshing) {
        return (
            <div className="flex items-center justify-center h-full">
                <div className="animate-spin rounded-full h-16 w-16 border-t-2 border-b-2 border-blue-500"></div>
                <span className="ml-density-md text-gray-600 dark:text-gray-300">
                    Loading Workflow Debug Data...
                </span>
            </div>
        )
    }

    // Render error state
    if (error) {
        return (
            <div className="flex flex-col items-center justify-center h-full p-density-lg text-center">
                <div
                    className="bg-red-100 dark:bg-red-900/30 border border-red-400 dark:border-red-600 text-red-700 dark:text-red-200 px-density-lg py-density-sm rounded relative mb-density-md"
                    role="alert"
                >
                    <strong className="font-bold">Error!</strong>
                    <span className="block sm:inline ml-density-sm">
                        {error}
                    </span>
                </div>
                <a
                    href="/indexer/workflow_runs"
                    className="text-blue-600 dark:text-blue-400 hover:underline"
                >
                    Back to Workflows
                </a>
            </div>
        )
    }

    // Render Debug UI
    if (!analysisData) {
        return (
            <div className="p-density-lg text-gray-500">
                No analysis data available.
            </div>
        )
    }

    const currentEvent = analysisData.events[currentEventIndex]
    const maxEvents = analysisData.events.length - 1

    // Extract workflow data for status banner
    const workflowData = {
        workflow_status: analysisData.workflow_status,
        workflow_start_time: analysisData.workflow_start_time,
        workflow_close_time: analysisData.workflow_close_time,
        workflow_execution_info: analysisData.workflow_execution_info,
    }

    return (
        <div className="flex flex-col h-full bg-gray-50 dark:bg-gray-900 min-w-full">
            <header className="bg-white dark:bg-gray-800 p-density-md flex items-center justify-between border-b dark:border-gray-700 flex-shrink-0">
                <div className="mx-auto w-full flex items-center justify-between">
                    <h3 className="text-xl font-semibold text-gray-900 dark:text-gray-100">
                        Workflow Debug:{' '}
                        <span className="font-mono text-sm bg-gray-100 dark:bg-gray-700 px-density-xs py-density-xs rounded">
                            {workflowID}
                            {runID ? `/${runID}` : ''}
                        </span>
                        {isRefreshing && (
                            <span className="ml-density-sm text-xs text-blue-600 dark:text-blue-400 animate-pulse">
                                Refreshing...
                            </span>
                        )}
                    </h3>
                    <div className="flex items-center gap-density-sm">
                        {workflowID && (
                            <temporal-button
                                workflow-id={workflowID}
                                run-id={runID}
                                grafana-base-path={workflowLogsURL}
                                temporal-ui-base-path={temporalUIBaseURL}
                            />
                        )}
                        <a
                            href="/indexer/workflow_runs"
                            className="px-density-md py-density-sm bg-gray-100 hover:bg-gray-200 dark:bg-gray-700 dark:hover:bg-gray-600 text-sm font-medium text-gray-700 dark:text-gray-200 rounded-md"
                        >
                            Back to Workflows
                        </a>
                    </div>
                </div>
            </header>

            <main className="p-density-lg flex-grow flex flex-col">
                <div className="mx-auto flex flex-col gap-density-lg flex-grow w-full">
                    {workflowData.workflow_status && (
                        <div className="workflow-status flex-shrink-0">
                            <WorkflowStatusBanner
                                workflowData={workflowData}
                                onRefresh={handleRefresh}
                            />
                        </div>
                    )}

                    <div className="flex flex-col md:flex-row gap-density-lg flex-grow min-h-0">
                        <div className="w-full md:w-2/3 flex flex-col min-h-0">
                            <div className="flex flex-row justify-between flex-shrink-0">
                                <h4 className="text-base font-medium mb-density-sm text-gray-700 dark:text-gray-300">
                                    {scriptName || 'Script Content'}
                                </h4>
                                <label className="text-sm text-secondary-foreground">
                                    Theme:
                                    <select
                                        className="nv-select-trigger text-sm text-primary-foreground"
                                        name="select-theme"
                                        value={theme}
                                        onChange={(e) => {
                                            setTheme(e.target.value)
                                            localStorage.setItem(
                                                'editor-theme',
                                                e.target.value
                                            )
                                        }}
                                    >
                                        <option value="basic">Basic</option>
                                        <option value="github">GitHub</option>
                                        <option value="material">
                                            Material
                                        </option>
                                        <option value="solarized">
                                            Solarized
                                        </option>
                                        <option value="tokyo">Tokyo</option>
                                        <option value="vscode">VS Code</option>
                                        <option value="xcode">Xcode</option>
                                    </select>
                                </label>
                            </div>
                            <div
                                className="flex-grow min-h-0 overflow-hidden bg-white dark:bg-gray-800 rounded-md border border-gray-200 dark:border-gray-700"
                                data-theme={theme}
                            >
                                <ReadOnlyStarlarkEditor
                                    ariaLabel="Workflow Starlark source"
                                    content={scriptContent}
                                    lineNumber={sourceLineFromFunctionCall(
                                        lastFunctionCallEvent
                                    )}
                                    revealSelectedLine={
                                        shouldRevealSelectedLine
                                    }
                                    testId="debug-source-monaco"
                                    theme={theme}
                                />
                            </div>
                        </div>

                        <div className="w-full md:w-1/3">
                            <div className="sticky top-0 max-h-[calc(100vh-8rem)] overflow-y-auto flex flex-col gap-density-md p-density-sm dark:bg-gray-900">
                                <h4 className="text-base mt-density-lg font-medium text-gray-700 dark:text-gray-300 flex-shrink-0">
                                    {analysisData.events.length} Total Events
                                </h4>
                                <div className="scrubber-container flex flex-col items-center gap-density-sm bg-white dark:bg-gray-800 p-density-sm rounded-md border border-gray-200 dark:border-gray-700 flex-shrink-0">
                                    <div className="flex items-center gap-density-sm w-full">
                                        <label
                                            htmlFor="event-slider"
                                            className="text-sm font-medium text-gray-700 dark:text-gray-300 whitespace-nowrap flex-shrink-0"
                                        >
                                            Event:
                                        </label>
                                        <input
                                            type="range"
                                            id="event-slider"
                                            min="0"
                                            max={maxEvents}
                                            value={currentEventIndex}
                                            onChange={handleSliderChange}
                                            className="h-2 bg-gray-200 dark:bg-gray-600 rounded-lg appearance-none cursor-pointer flex-1"
                                        />
                                        <span className="text-sm font-mono text-gray-600 dark:text-gray-400 p-density-xs bg-gray-100 dark:bg-gray-700 rounded min-w-[50px] text-center flex-shrink-0">
                                            {currentEventIndex + 1} /{' '}
                                            {maxEvents + 1}
                                        </span>
                                    </div>
                                    <div className="text-sm text-gray-600 dark:text-gray-400">
                                        You can step through the events by
                                        clicking on the slider and pressing
                                        arrow keys on your keyboard.
                                    </div>
                                </div>

                                <div className="flex-grow">
                                    <RawWorkflowEventDetails
                                        event={currentEvent}
                                    />
                                </div>
                            </div>
                        </div>
                    </div>
                </div>
            </main>
        </div>
    )
}

// --- Mount Application ---
const rootElement = document.getElementById('workflow-debug-root')
if (rootElement) {
    const root = ReactDOM.createRoot(rootElement)
    root.render(
        <React.StrictMode>
            <WorkflowDebugApp />
        </React.StrictMode>
    )
}
