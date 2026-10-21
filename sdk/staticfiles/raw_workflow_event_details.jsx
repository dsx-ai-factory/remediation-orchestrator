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
                className="event-details w-full max-w-full min-w-0 space-y-3"
                data-event-sequence-id={event.sequence_id}
                data-testid="selected-event-details"
            >
                <div className="flex min-w-0 items-start justify-between gap-2">
                    <div className="min-w-0">
                        <h3 nve-text="body semibold" className="break-words">
                            <span
                                className={`inline-block rounded-md px-2 py-1 text-sm ${getEventTypeColor(event.type)}`}
                            >
                                {event.type}
                            </span>
                        </h3>
                        <p nve-text="body sm muted">
                            Sequence #{event.sequence_id}
                        </p>
                    </div>
                    <nve-button
                        container="flat"
                        size="sm"
                        onClick={handleCopyToClipboard}
                        aria-label="Copy event payload"
                    >
                        <nve-icon
                            name="copy"
                            size="sm"
                            aria-hidden="true"
                        ></nve-icon>
                        Copy
                    </nve-button>
                </div>
                {event.timing && (
                    <div
                        className="flex flex-wrap items-baseline gap-x-2 gap-y-1"
                        nve-text="body sm muted"
                    >
                        <span>Occurred</span>
                        <span nve-text="monospace">
                            {formatTimestamp(event.timing.timestamp)}
                        </span>
                    </div>
                )}
                <div className="space-y-2">
                    <h4 nve-text="body semibold">Payload</h4>
                    <pre className="max-w-full overflow-auto whitespace-pre-wrap break-words rounded border border-gray-200 p-3 font-mono text-xs dark:border-gray-700">
                        {renderDetails(event.details)}
                    </pre>
                </div>
            </div>
        )
    }
)
