// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import React from 'react'

function formatTimestamp(isoString) {
    if (!isoString) return ''
    try {
        const date = new Date(isoString)
        return date.toLocaleString() // More detailed timestamp for debugging
    } catch (e) {
        console.warn('Error formatting timestamp:', isoString, e)
        return ''
    }
}

function renderDetails(details) {
    if (!details) return 'No details available.'
    try {
        // Pretty print the details map
        return JSON.stringify(details, null, 2)
    } catch (e) {
        console.error('Error stringifying event details:', e)
        return 'Error displaying details.'
    }
}

function getEventTypeColor(type) {
    switch (type) {
        case 'FunctionCall':
            return 'bg-purple-100 dark:bg-purple-900/30 text-purple-800 dark:text-purple-200'
        case 'FunctionReturn':
            return 'bg-indigo-100 dark:bg-indigo-900/30 text-indigo-800 dark:text-indigo-200'
        case 'ActivityStart':
            return 'bg-blue-100 dark:bg-blue-900/30 text-blue-800 dark:text-blue-200'
        case 'ActivityComplete':
            return 'bg-green-100 dark:bg-green-900/30 text-green-800 dark:text-green-200'
        case 'ActivityFail':
            return 'bg-red-100 dark:bg-red-900/30 text-red-800 dark:text-red-200'
        case 'OnFailureHandlerStarted':
            return 'bg-red-100 dark:bg-red-900/30 text-red-800 dark:text-red-200'
        case 'OnFailureHandlerFailed':
            return 'bg-red-100 dark:bg-red-900/30 text-red-800 dark:text-red-200'
        case 'OnFailureHandlerCompleted':
            return 'bg-green-100 dark:bg-green-900/30 text-green-800 dark:text-green-200'
        default:
            return 'bg-gray-100 dark:bg-gray-800 text-gray-800 dark:text-gray-200'
    }
}

export const RawWorkflowEventDetails = React.memo(
    function RawWorkflowEventDetails({ event }) {
        if (!event)
            return (
                <div className="p-density-md text-gray-500 bg-white dark:bg-gray-800 rounded-md border border-gray-200 dark:border-gray-700">
                    Select an event using the slider.
                </div>
            )

        function handleCopyToClipboard(clickEvent) {
            return window.maestro.copyToClipboard(
                JSON.stringify(event.details, null, 2),
                { tooltipTrigger: clickEvent.currentTarget }
            )
        }

        return (
            <div
                className="event-details p-density-md bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700 rounded-md"
                data-event-sequence-id={event.sequence_id}
                data-testid="selected-event-details"
            >
                <div
                    className={`flex items-center justify-between mb-density-md pb-density-sm border-b border-gray-200 dark:border-gray-700`}
                >
                    <h4 className="text-lg font-semibold text-gray-800 dark:text-gray-200">
                        Event {event.sequence_id}
                    </h4>
                    <span
                        className={`text-sm px-density-sm py-density-xs rounded-md ${getEventTypeColor(event.type)}`}
                    >
                        {event.type}
                    </span>
                </div>

                {event.timing && (
                    <div className="timing-info mb-density-md p-density-sm text-xs text-gray-700 dark:text-gray-300 bg-gray-50 dark:bg-gray-700 border border-gray-200 dark:border-gray-700 rounded-md">
                        <h5 className="font-medium mb-xs">
                            Timing Information
                        </h5>
                        <div>
                            <span className="font-medium">Occurred:</span>{' '}
                            {formatTimestamp(event.timing.timestamp)}
                        </div>
                    </div>
                )}

                <div>
                    <div className="flex items-center justify-between mb-xs">
                        <h5 className="font-medium text-sm text-gray-700 dark:text-gray-300">
                            Event Details
                        </h5>
                        <button
                            onClick={handleCopyToClipboard}
                            className="cursor-pointer px-density-sm py-density-xs bg-blue-100 hover:bg-blue-200 dark:bg-blue-800 dark:hover:bg-blue-700 text-blue-800 dark:text-blue-200 text-xs font-medium rounded transition-colors flex items-center"
                        >
                            <svg
                                xmlns="http://www.w3.org/2000/svg"
                                className="h-3 w-3 mr-1"
                                fill="none"
                                viewBox="0 0 24 24"
                                stroke="currentColor"
                            >
                                <path
                                    strokeLinecap="round"
                                    strokeLinejoin="round"
                                    strokeWidth={2}
                                    d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z"
                                />
                            </svg>
                            Copy
                        </button>
                    </div>
                    <pre className="text-xs bg-gray-50 dark:bg-gray-700 p-density-sm rounded-md border border-gray-200 dark:border-gray-700 overflow-auto max-h-96">
                        {renderDetails(event.details)}
                    </pre>
                </div>
            </div>
        )
    }
)
