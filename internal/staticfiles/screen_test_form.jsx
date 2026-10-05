// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import React, { useState, useEffect, useCallback, useRef } from 'react'
import ReactDOM from 'react-dom'
import { createRoot } from 'react-dom/client'
import { TagsInput } from './components/TagsInput'

// Screen test routes are per-tenant. This form is reached via ?tenant=<id>; carry
// that tenant on every client-side call, or the request falls back to the default
// tenant, which has no screentest routes, and 404s.
function withTenant(path) {
    const tenant = new URLSearchParams(window.location.search).get('tenant')
    if (!tenant) return path
    const separator = path.includes('?') ? '&' : '?'
    return `${path}${separator}tenant=${encodeURIComponent(tenant)}`
}

function RequiredFieldMark() {
    return (
        <span style={{ color: 'var(--nve-ref-color-red-tomato-800)' }}>*</span>
    )
}

function selectErrorStyle(hasError) {
    return hasError
        ? { '--nve-input-border-color': 'var(--nve-ref-color-red-tomato-800)' }
        : {}
}

function cardErrorOutlineStyle(hasError) {
    return hasError
        ? {
              boxShadow: '0 0 0 2px var(--nve-ref-color-red-tomato-800)',
              boxSizing: 'border-box',
          }
        : undefined
}

function InlineAppLink({ href, children }) {
    return (
        <a
            href={withTenant(href)}
            style={{
                color: 'var(--nve-sys-link-color)',
                textDecoration: 'underline',
                cursor: 'pointer',
            }}
        >
            {children}
        </a>
    )
}

function SummaryField({ label, children }) {
    return (
        <div
            style={{
                display: 'grid',
                gridTemplateColumns: '14rem minmax(0, 1fr)',
                columnGap: 'var(--nve-ref-space-md)',
                alignItems: 'start',
            }}
        >
            <span
                nve-text="body sm"
                style={{
                    fontWeight: 600,
                }}
            >
                {label}
            </span>
            <div
                nve-text="body sm"
                style={{
                    minWidth: 0,
                    wordBreak: 'break-word',
                }}
            >
                {children}
            </div>
        </div>
    )
}

function buildLaunchArgMessage(description, defaultValue) {
    const hasDescription = Boolean(description)
    const hasDefault = defaultValue != null && String(defaultValue) !== ''

    if (!hasDescription && !hasDefault) return null
    if (hasDescription && !hasDefault) return description
    if (!hasDescription && hasDefault) return `Default: ${String(defaultValue)}`
    return `${description} · Default: ${String(defaultValue)}`
}

function ScreenFormShell({ children }) {
    return (
        <div
            style={{
                display: 'flex',
                flexDirection: 'column',
                height: '100%',
                background: 'var(--nve-sys-layer-canvas-background)',
            }}
        >
            {children}
        </div>
    )
}

function ScreenFormBreadcrumb() {
    return (
        <header
            style={{
                flexShrink: 0,
                borderBottom: '1px solid var(--nve-ref-border-color)',
            }}
        >
            <nav>
                <div nve-layout="row gap:md align:vertical-center pad:md">
                    <InlineAppLink href="/screen-test">
                        Screen Test Workflows
                    </InlineAppLink>
                    <span nve-text="body sm muted">/</span>
                    <span nve-text="body sm emphasis">New Workflow</span>
                </div>
            </nav>
        </header>
    )
}

// Phase type constants - must match backend
const PHASE_TYPES = {
    RANDOM: 'fpt_random',
    REGEX: 'regex',
    INDIVIDUAL: 'individual',
    SINGLE: 'single',
    SLURM_TOPOLOGY: 'slurm_topology',
}

// Phase type display information
const _PHASE_TYPE_INFO_OPTIONS = {
    [PHASE_TYPES.RANDOM]: {
        name: 'Random Grouping',
        description: 'Group nodes randomly with specified size',
        icon: '🎲',
        hasSettings: true,
    },
    [PHASE_TYPES.REGEX]: {
        name: 'Regex Pattern Grouping',
        description: 'Group nodes based on regex pattern matches',
        icon: '🔍',
        hasSettings: true,
    },
    [PHASE_TYPES.INDIVIDUAL]: {
        name: 'Individual Nodes',
        description: 'Test each node individually',
        icon: '1️⃣',
        hasSettings: false,
    },
    [PHASE_TYPES.SINGLE]: {
        name: 'Single Group',
        description: 'Test all nodes together in one group',
        icon: '🎯',
        hasSettings: false,
    },
    [PHASE_TYPES.SLURM_TOPOLOGY]: {
        name: 'Slurm Topology',
        description: 'Test nodes in the same slurm topology block',
        icon: '🗺️',
        hasSettings: false,
    },
}

/** @type {Map<string, { name: string; description: string; icon: string; hasSettings: boolean }>} */
const PHASE_TYPE_INFO = new Map()

/**
 * Initializes the PHASE_TYPE_INFO map with phase type information, optionally excluding specified phase types.
 * @param {string[]} exclude - Array of phase type keys to exclude from initialization
 */
function initPhaseTypeInfo(exclude = []) {
    for (const [key, val] of Object.entries(_PHASE_TYPE_INFO_OPTIONS)) {
        if (!exclude.includes(key)) {
            PHASE_TYPE_INFO.set(key, val)
        }
    }
}

const LAUNCH_ARG_TEXTAREA_CHAR_THRESHOLD = 80

// Display-only: render a launch-arg NAME as a spaced label so text-transform
// capitalize separates words (snst_sdl_duration -> "Snst Sdl Duration"). The raw
// name is unchanged and stays the state/submission key — never pass the result
// back into launch-arg state.
function formatArgLabel(name) {
    return String(name).replace(/_/g, ' ')
}

// Node selection mode constants
const NODE_SELECTION_MODES = {
    SLURM: 'slurm',
    EXPLICIT: 'explicit',
    CATEGORY: 'category',
}

function buildNodeSelectionApiPayload(mode, ns) {
    if (mode === NODE_SELECTION_MODES.SLURM) {
        return {
            slurm_reservation: ns.slurm_reservation,
            node_states: ns.node_states,
            hostname_regex: ns.hostname_regex,
            regex_group_index: parseInt(ns.regex_group_index) || 1,
            target_groups: ns.target_groups.filter(Boolean),
        }
    }
    if (mode === NODE_SELECTION_MODES.EXPLICIT) {
        return {
            explicit_nodes: ns.explicit_nodes.filter(Boolean),
        }
    }
    if (mode === NODE_SELECTION_MODES.CATEGORY) {
        return {
            categories: ns.categories,
            hostname_regex: ns.hostname_regex,
            regex_group_index: parseInt(ns.regex_group_index) || 1,
            target_groups: ns.target_groups.filter(Boolean),
        }
    }
    return {}
}

// Validation workflow mode constants
const VALIDATION_WORKFLOW_MODES = {
    LATEST_SCRIPT: 'latest_script',
    EXPLICIT_SCRIPT_ID: 'explicit_script_id',
}

// Default phase configuration used when no phases are set
const DEFAULT_PHASE_CONFIG = [
    {
        name: 'Single Group Phase',
        phase_type: PHASE_TYPES.SINGLE,
    },
]

// Node preview component
const NodePreviewPanel = React.memo(
    ({
        nodeSelection,
        nodeSelectionMode,
        visible,
        preview: previewProp,
        isLoading: isLoadingProp,
        error: errorProp,
    }) => {
        const [internalPreview, setInternalPreview] = useState(null)
        const [internalIsLoading, setInternalIsLoading] = useState(false)
        const [internalError, setInternalError] = useState(null)

        // Use props if provided, otherwise use internal state
        const preview =
            previewProp !== undefined ? previewProp : internalPreview
        const isLoading =
            isLoadingProp !== undefined ? isLoadingProp : internalIsLoading
        const error = errorProp !== undefined ? errorProp : internalError

        const fetchPreview = useCallback(async () => {
            if (!visible) return
            // Skip fetching if preview data is provided from parent
            if (previewProp !== undefined) return

            setInternalIsLoading(true)
            setInternalError(null)

            const previewBody =
                nodeSelectionMode !== undefined && nodeSelectionMode !== null
                    ? buildNodeSelectionApiPayload(
                          nodeSelectionMode,
                          nodeSelection
                      )
                    : nodeSelection

            try {
                const response = await window.maestro.fetch(
                    withTenant('/screen-test/preview-nodes'),
                    {
                        method: 'POST',
                        headers: {
                            'Content-Type': 'application/json',
                        },
                        body: JSON.stringify(previewBody),
                    }
                )

                if (response.ok) {
                    const data = await response.json()
                    setInternalPreview(data)
                } else {
                    const errorText = await response.text()
                    setInternalError(`Failed to preview nodes: ${errorText}`)
                }
            } catch (err) {
                setInternalError(`Failed to preview nodes: ${err.message}`)
            } finally {
                setInternalIsLoading(false)
            }
        }, [nodeSelection, nodeSelectionMode, visible, previewProp])

        useEffect(() => {
            if (visible && previewProp === undefined) {
                const timer = setTimeout(fetchPreview, 500) // Debounce
                return () => {
                    return clearTimeout(timer)
                }
            }
        }, [fetchPreview, visible, previewProp])

        if (!visible) return null

        return (
            <nve-card
                container="flat"
                style={{ width: '100%', marginTop: 'var(--nve-ref-space-lg)' }}
            >
                <nve-card-header>
                    <h4 nve-text="label emphasis">Node Preview</h4>
                </nve-card-header>
                <nve-card-content nve-layout="column gap:md">
                    {isLoading && (
                        <div
                            nve-layout="row gap:sm align:vertical-center"
                            nve-text="body muted"
                        >
                            <nve-progress-ring size="xs" status="accent" />
                            Loading preview...
                        </div>
                    )}

                    {error && (
                        <nve-alert status="danger">
                            <span nve-text="body sm">{error}</span>
                        </nve-alert>
                    )}

                    {preview && !isLoading && (
                        <div nve-layout="column gap:md">
                            <div
                                nve-layout="row gap:md align:vertical-center"
                                style={{ justifyContent: 'space-between' }}
                            >
                                <span nve-text="body">Total Nodes:</span>
                                <span nve-text="body">{preview.count}</span>
                            </div>

                            {preview.node_list && (
                                <div nve-layout="column gap:xs">
                                    <span nve-text="label sm">
                                        SLURM Format:
                                    </span>
                                    <code
                                        nve-text="body sm"
                                        style={{
                                            display: 'block',
                                            padding: 'var(--nve-ref-space-sm)',
                                            background:
                                                'var(--nve-sys-layer-floating-background)',
                                            borderRadius:
                                                'var(--nve-ref-border-radius-sm)',
                                            fontFamily: 'monospace',
                                            wordBreak: 'break-all',
                                        }}
                                    >
                                        {preview.node_list}
                                    </code>
                                </div>
                            )}

                            {preview.sample_nodes &&
                                preview.sample_nodes.length > 0 && (
                                    <div nve-layout="column gap:xs">
                                        <span nve-text="label sm">
                                            Sample Nodes{' '}
                                            {preview.count >
                                                preview.sample_nodes.length &&
                                                `(first ${preview.sample_nodes.length})`}
                                            :
                                        </span>
                                        <div nve-layout="row gap:xs align:wrap">
                                            {preview.sample_nodes.map(
                                                (node) => {
                                                    return (
                                                        <nve-tag
                                                            key={node}
                                                            color="gray-slate"
                                                        >
                                                            <span
                                                                nve-text="body sm"
                                                                style={{
                                                                    fontFamily:
                                                                        'monospace',
                                                                }}
                                                            >
                                                                {node}
                                                            </span>
                                                        </nve-tag>
                                                    )
                                                }
                                            )}
                                        </div>
                                    </div>
                                )}
                        </div>
                    )}
                </nve-card-content>
            </nve-card>
        )
    }
)

// Individual node conflict item component
function NodeConflictItem({ conflict }) {
    return (
        <nve-card
            container="flat"
            style={{
                width: '100%',
                border: '1px solid var(--nve-ref-color-red-tomato-600)',
            }}
        >
            <nve-card-content nve-layout="column gap:sm">
                <div
                    nve-layout="row gap:md align:vertical-start"
                    style={{
                        justifyContent: 'space-between',
                        flexWrap: 'wrap',
                    }}
                >
                    <div
                        nve-layout="column gap:xs"
                        style={{ flex: '1 1 12rem' }}
                    >
                        <div nve-text="body sm">
                            Screen Test:{' '}
                            <code
                                style={{
                                    fontFamily: 'monospace',
                                    fontSize: '0.75rem',
                                }}
                            >
                                {conflict.workflow_id || 'Unknown'}
                            </code>
                        </div>
                        <div nve-text="body xs muted">
                            Started:{' '}
                            {conflict.start_time ? (
                                <span
                                    dangerouslySetInnerHTML={{
                                        __html: `<time-renderer timestamp="${conflict.start_time}"></time-renderer>`,
                                    }}
                                />
                            ) : (
                                'Unknown'
                            )}
                        </div>
                    </div>
                    <a
                        href={withTenant(
                            `/screen-test/status/${conflict.workflow_id}`
                        )}
                        style={{
                            color: 'var(--nve-sys-link-color)',
                            fontSize: '0.75rem',
                            fontWeight: 500,
                            whiteSpace: 'nowrap',
                            textDecoration: 'underline',
                        }}
                    >
                        View Test →
                    </a>
                </div>
                <div nve-layout="column gap:xs">
                    <span nve-text="body sm">
                        Locked Nodes ({conflict.node_count}):
                    </span>
                    <code
                        nve-text="body xs"
                        style={{
                            display: 'block',
                            marginTop: 'var(--nve-ref-space-xs)',
                            padding: 'var(--nve-ref-space-sm)',
                            background:
                                'var(--nve-sys-layer-floating-background)',
                            borderRadius: 'var(--nve-ref-border-radius-sm)',
                            fontFamily: 'monospace',
                            wordBreak: 'break-all',
                        }}
                    >
                        {conflict.node_list_syntax}
                    </code>
                </div>
            </nve-card-content>
        </nve-card>
    )
}

// Node conflicts panel component
function NodeConflictsPanel({ conflicts }) {
    if (!conflicts || conflicts.length === 0) {
        return null
    }

    return (
        <nve-alert-group>
            <nve-alert status="danger">
                <div nve-layout="row gap:md align:vertical-start">
                    <nve-icon
                        name="lock"
                        size="sm"
                        style={{
                            flexShrink: 0,
                            color: 'var(--nve-ref-color-red-tomato-800)',
                        }}
                    />
                    <div
                        nve-layout="column gap:sm"
                        style={{ flex: '1 1 auto' }}
                    >
                        <span nve-text="label sm emphasis">
                            Locked Nodes Detected
                        </span>
                        <p nve-text="body sm">
                            The following nodes are locked by other running
                            screen tests. You cannot proceed until these nodes
                            are released.
                        </p>
                        <div nve-layout="column gap:md">
                            {conflicts.map((conflict, idx) => {
                                return (
                                    <NodeConflictItem
                                        key={idx}
                                        conflict={conflict}
                                    />
                                )
                            })}
                        </div>
                    </div>
                </div>
            </nve-alert>
        </nve-alert-group>
    )
}

function HostnameRegexFilter({
    nodeSelection,
    updateNodeSelection,
    rawTargetGroups,
    setRawTargetGroups,
}) {
    return (
        <>
            <nve-input style={{ width: '100%' }}>
                <label>Hostname Filter (Regex)</label>
                <input
                    type="text"
                    value={nodeSelection.hostname_regex}
                    onChange={(e) => {
                        return updateNodeSelection(
                            'hostname_regex',
                            e.target.value
                        )
                    }}
                    placeholder="e.g., ^node-rack(\d+)-.*"
                    style={{
                        fontFamily: 'monospace',
                        fontSize: 'var(--nve-ref-font-size-sm)',
                    }}
                />
                <nve-control-message>
                    Optional: Filter nodes by hostname pattern
                </nve-control-message>
            </nve-input>

            {nodeSelection.hostname_regex && (
                <div
                    nve-layout="column gap:md"
                    style={{
                        marginLeft: 'var(--nve-ref-space-md)',
                        paddingLeft: 'var(--nve-ref-space-md)',
                        borderLeft: '2px solid var(--nve-ref-border-color)',
                    }}
                >
                    <nve-input style={{ width: '100%' }}>
                        <label>Capture Group Index</label>
                        <input
                            type="number"
                            min="1"
                            value={nodeSelection.regex_group_index}
                            onChange={(e) => {
                                return updateNodeSelection(
                                    'regex_group_index',
                                    e.target.value === ''
                                        ? ''
                                        : parseInt(e.target.value) || 1
                                )
                            }}
                            onBlur={(e) => {
                                if (
                                    e.target.value === '' ||
                                    parseInt(e.target.value) < 1
                                ) {
                                    updateNodeSelection('regex_group_index', 1)
                                }
                            }}
                            style={{ width: '8rem' }}
                        />
                        <nve-control-message>
                            Which capture group to use for filtering (1-based)
                        </nve-control-message>
                    </nve-input>

                    <nve-input style={{ width: '100%' }}>
                        <label>Target Groups</label>
                        <input
                            type="text"
                            value={rawTargetGroups}
                            onChange={(e) => {
                                setRawTargetGroups(e.target.value)
                                updateNodeSelection(
                                    'target_groups',
                                    e.target.value
                                        .split(',')
                                        .map((s) => {
                                            return s.trim()
                                        })
                                        .filter((s) => {
                                            return s
                                        })
                                )
                            }}
                            placeholder="e.g., 72, 73, 74"
                        />
                        <nve-control-message>
                            Comma-separated list of group values to include
                        </nve-control-message>
                    </nve-input>
                </div>
            )}
        </>
    )
}

const ScriptVersionPicker = React.memo(
    ({
        scriptId,
        selectedEntrypoint,
        validationErrors,
        validationWorkflowMode,
        scriptIdLookupResult,
        scriptIdSearchDebounceRef,
        hasSearchedEntrypointsByScriptId,
        isLoadingEntrypointsByScriptId,
        scriptIdLookupEntrypoints,
        scriptIdSectionMessage,
        availableEntrypoints,
        handleEntrypointChange,
        setScriptId,
        setEntrypointName,
        setSelectedEntrypoint,
        setHasSearchedScriptInfoByScriptId,
        fetchScriptInfoByScriptId,
        setValidationErrors,
        clearScriptIdSectionState,
        setValidationWorkflowMode,
        validationWorkflowSectionRef,
    }) => {
        const [hoveredExplicitEntrypoint, setHoveredExplicitEntrypoint] =
            useState(null)

        return (
            <nve-card
                ref={validationWorkflowSectionRef}
                style={{
                    width: '100%',
                    ...cardErrorOutlineStyle(validationErrors.entrypoint),
                }}
            >
                <nve-card-header>
                    <div nve-layout="row gap:sm align:vertical-center">
                        <nve-icon
                            name="document"
                            size="sm"
                            style={{
                                color: 'var(--nve-sys-text-muted-color)',
                            }}
                        />
                        <h2 nve-text="heading medium">
                            Validation Workflow <RequiredFieldMark />
                        </h2>
                    </div>
                </nve-card-header>
                <nve-card-content nve-layout="column gap:md">
                    {/* Validation Workflow mode tabs */}
                    <nve-tabs
                        behavior-select
                        style={{
                            borderBottom:
                                '1px solid var(--nve-ref-border-color)',
                        }}
                    >
                        <nve-tabs-item
                            selected={
                                validationWorkflowMode ===
                                VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT
                            }
                            onClick={() => {
                                clearScriptIdSectionState()
                                return setValidationWorkflowMode(
                                    VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT
                                )
                            }}
                        >
                            Latest Script
                        </nve-tabs-item>
                        <nve-tabs-item
                            selected={
                                validationWorkflowMode ===
                                VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                            }
                            onClick={() => {
                                clearScriptIdSectionState()
                                return setValidationWorkflowMode(
                                    VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                                )
                            }}
                        >
                            Explicit Script Version (Script ID)
                        </nve-tabs-item>
                    </nve-tabs>

                    {/* Latest Script mode */}
                    {validationWorkflowMode ===
                        VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT && (
                        <>
                            <nve-select
                                style={{
                                    width: '100%',
                                    ...selectErrorStyle(
                                        validationErrors.entrypoint
                                    ),
                                }}
                            >
                                <label>
                                    Select Screen Test Validation Workflow{' '}
                                    <RequiredFieldMark />
                                </label>
                                <select
                                    value={selectedEntrypoint}
                                    onChange={(e) => {
                                        if (validationErrors.entrypoint) {
                                            setValidationErrors((prev) => ({
                                                ...prev,
                                                entrypoint: false,
                                            }))
                                        }
                                        return handleEntrypointChange(
                                            e.target.value
                                        )
                                    }}
                                    required
                                >
                                    <option value="">
                                        Select a validation workflow...
                                    </option>
                                    {(availableEntrypoints || []).map((ep) => {
                                        return (
                                            <option
                                                key={ep.Script}
                                                value={ep.Script}
                                            >
                                                {ep.ScriptName} → {ep.Name}
                                            </option>
                                        )
                                    })}
                                </select>
                            </nve-select>
                            {validationErrors.entrypoint &&
                                validationWorkflowMode ===
                                    VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT && (
                                    <nve-alert status="danger">
                                        <span nve-text="body sm">
                                            Please select a validation workflow
                                        </span>
                                    </nve-alert>
                                )}
                        </>
                    )}

                    {/* Explicit Script Version (Script ID) mode */}
                    {validationWorkflowMode ===
                        VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID && (
                        <div
                            data-script-id-section
                            nve-layout="column gap:md align:horizontal-stretch"
                            style={{ width: '100%', minWidth: 0 }}
                        >
                            <nve-input style={{ width: '100%' }}>
                                <label>
                                    Script ID <RequiredFieldMark />
                                </label>
                                <input
                                    type="text"
                                    value={scriptId ?? ''}
                                    onChange={(e) => {
                                        const v = e.target.value
                                        const trimmed = (v ?? '').trim()
                                        if (scriptIdSearchDebounceRef.current) {
                                            clearTimeout(
                                                scriptIdSearchDebounceRef.current
                                            )
                                            scriptIdSearchDebounceRef.current =
                                                null
                                        }
                                        setScriptId(v)
                                        setEntrypointName('')
                                        setSelectedEntrypoint('')
                                        setHasSearchedScriptInfoByScriptId(
                                            false
                                        )
                                        if (validationErrors.entrypoint) {
                                            setValidationErrors((prev) => ({
                                                ...prev,
                                                entrypoint: false,
                                            }))
                                        }
                                        if (!trimmed) {
                                            clearScriptIdSectionState()
                                        } else {
                                            scriptIdSearchDebounceRef.current =
                                                setTimeout(() => {
                                                    fetchScriptInfoByScriptId(v)
                                                    scriptIdSearchDebounceRef.current =
                                                        null
                                                }, 400)
                                        }
                                    }}
                                />
                                <nve-control-message>
                                    Enter a Script ID (Script Version);
                                    entrypoints load automatically. To find a
                                    Script ID (Script Version), go to{' '}
                                    <InlineAppLink href="/script">
                                        Script Explorer.
                                    </InlineAppLink>
                                </nve-control-message>
                            </nve-input>

                            {hasSearchedEntrypointsByScriptId &&
                                (scriptIdLookupEntrypoints.length > 0 ||
                                    isLoadingEntrypointsByScriptId) && (
                                    <>
                                        {/* Show script name, script ID link, created at, created by */}
                                        {scriptIdLookupResult?.script && (
                                            <nve-card
                                                container="flat"
                                                style={{
                                                    width: '100%',
                                                    borderRadius:
                                                        'var(--nve-ref-border-radius-md)',
                                                }}
                                            >
                                                <nve-card-header>
                                                    <h3 nve-text="body lg">
                                                        Script Information
                                                    </h3>
                                                </nve-card-header>
                                                <nve-card-content nve-layout="column gap:xs">
                                                    <span nve-text="body muted">
                                                        Script Name:{' '}
                                                        {
                                                            scriptIdLookupResult
                                                                .script.name
                                                        }
                                                    </span>
                                                    <span nve-text="body muted">
                                                        Script ID:{' '}
                                                        <InlineAppLink
                                                            href={`/script/${encodeURIComponent(scriptIdLookupResult.script.name)}/${scriptIdLookupResult.script.scriptId}`}
                                                        >
                                                            {
                                                                scriptIdLookupResult
                                                                    .script
                                                                    .scriptId
                                                            }
                                                        </InlineAppLink>
                                                    </span>
                                                    <span nve-text="body muted">
                                                        Created At:{' '}
                                                        {
                                                            scriptIdLookupResult
                                                                .script
                                                                .createdAt
                                                        }
                                                    </span>
                                                    <span nve-text="body muted">
                                                        Created By:{' '}
                                                        {
                                                            scriptIdLookupResult
                                                                .script
                                                                .createdBy
                                                        }
                                                    </span>
                                                    <span
                                                        nve-text="body muted"
                                                        nve-layout="row gap:xs align:wrap align:vertical-center"
                                                    >
                                                        Script Tags:
                                                        {scriptIdLookupResult
                                                            .script.tags
                                                            .length > 0 &&
                                                            scriptIdLookupResult.script.tags.map(
                                                                (tag) => (
                                                                    <nve-tag
                                                                        key={
                                                                            tag
                                                                        }
                                                                        color="green-grass"
                                                                    >
                                                                        {tag}
                                                                    </nve-tag>
                                                                )
                                                            )}
                                                        {scriptIdLookupResult
                                                            .script.tags
                                                            .length === 0 && (
                                                            <span nve-text="body muted">
                                                                None
                                                            </span>
                                                        )}
                                                    </span>
                                                </nve-card-content>
                                            </nve-card>
                                        )}

                                        {/* Available Entrypoints by Script ID (single-select cards) */}
                                        <div nve-layout="column gap:sm">
                                            <h3 nve-text="body lg">
                                                Available Entrypoints by Script
                                                ID
                                            </h3>
                                            <div
                                                role="listbox"
                                                aria-label="Available entrypoints"
                                                nve-layout="column gap:sm"
                                                style={{
                                                    width: '100%',
                                                    minWidth: 0,
                                                }}
                                            >
                                                {scriptIdLookupEntrypoints.map(
                                                    (ep) => {
                                                        const isSelected =
                                                            selectedEntrypoint ===
                                                            ep.Name
                                                        const isHovered =
                                                            hoveredExplicitEntrypoint ===
                                                            ep.Name
                                                        const selectEntrypoint =
                                                            () => {
                                                                if (
                                                                    validationErrors.entrypoint
                                                                ) {
                                                                    setValidationErrors(
                                                                        (
                                                                            prev
                                                                        ) => ({
                                                                            ...prev,
                                                                            entrypoint: false,
                                                                        })
                                                                    )
                                                                }
                                                                if (
                                                                    isSelected
                                                                ) {
                                                                    setEntrypointName(
                                                                        ''
                                                                    )
                                                                    setSelectedEntrypoint(
                                                                        ''
                                                                    )
                                                                } else {
                                                                    setEntrypointName(
                                                                        ep.Name
                                                                    )
                                                                    setSelectedEntrypoint(
                                                                        ep.Name
                                                                    )
                                                                }
                                                            }
                                                        return (
                                                            <nve-card
                                                                key={ep.Name}
                                                                role="option"
                                                                aria-selected={
                                                                    isSelected
                                                                }
                                                                container="flat"
                                                                style={{
                                                                    width: '100%',
                                                                    minWidth: 0,
                                                                    cursor: 'pointer',
                                                                    boxSizing:
                                                                        'border-box',
                                                                    borderRadius:
                                                                        'var(--nve-ref-border-radius-md)',
                                                                    transition:
                                                                        'background-color 0.12s ease',
                                                                    ...(isHovered
                                                                        ? {
                                                                              background:
                                                                                  'var(--nve-sys-interaction-background-200)',
                                                                          }
                                                                        : {}),
                                                                    ...(isSelected
                                                                        ? {
                                                                              boxShadow:
                                                                                  '0 0 0 2px var(--nve-ref-color-blue-cobalt-600)',
                                                                          }
                                                                        : {}),
                                                                }}
                                                                onMouseEnter={() => {
                                                                    return setHoveredExplicitEntrypoint(
                                                                        ep.Name
                                                                    )
                                                                }}
                                                                onMouseLeave={() => {
                                                                    return setHoveredExplicitEntrypoint(
                                                                        (
                                                                            current
                                                                        ) => {
                                                                            return current ===
                                                                                ep.Name
                                                                                ? null
                                                                                : current
                                                                        }
                                                                    )
                                                                }}
                                                                onClick={
                                                                    selectEntrypoint
                                                                }
                                                            >
                                                                <nve-card-content
                                                                    nve-layout="row gap:sm align:vertical-center"
                                                                    style={{
                                                                        width: '100%',
                                                                        cursor: 'pointer',
                                                                        boxSizing:
                                                                            'border-box',
                                                                    }}
                                                                >
                                                                    <nve-checkbox
                                                                        style={{
                                                                            flexShrink: 0,
                                                                        }}
                                                                    >
                                                                        <input
                                                                            type="checkbox"
                                                                            checked={
                                                                                isSelected
                                                                            }
                                                                            readOnly
                                                                            tabIndex={
                                                                                -1
                                                                            }
                                                                            style={{
                                                                                pointerEvents:
                                                                                    'none',
                                                                            }}
                                                                            aria-label={`Select ${ep.Name}`}
                                                                        />
                                                                    </nve-checkbox>
                                                                    <span
                                                                        nve-text="body lg"
                                                                        style={{
                                                                            minWidth: 0,
                                                                            flex: '1 1 auto',
                                                                        }}
                                                                    >
                                                                        {
                                                                            ep.Name
                                                                        }
                                                                    </span>
                                                                </nve-card-content>
                                                            </nve-card>
                                                        )
                                                    }
                                                )}
                                            </div>
                                        </div>
                                    </>
                                )}
                            {scriptIdSectionMessage && (
                                <nve-alert status="danger">
                                    <span nve-text="body sm">
                                        {scriptIdSectionMessage}
                                    </span>
                                </nve-alert>
                            )}
                        </div>
                    )}
                </nve-card-content>
            </nve-card>
        )
    }
)

// Draggable phase item component (same as before)
const DraggablePhaseItem = React.memo(
    ({
        phase,
        index,
        onDragStart,
        onDragOver,
        onDrop,
        onEdit,
        onDelete,
        isDraggedOver,
    }) => {
        /** @type {{ name: string; description: string; icon: string; hasSettings: boolean }} */
        const phaseInfo = PHASE_TYPE_INFO.get(phase.phase_type)

        return (
            <div
                draggable
                onDragStart={(e) => {
                    return onDragStart(e, index)
                }}
                onDragOver={(e) => {
                    return onDragOver(e, index)
                }}
                onDrop={(e) => {
                    return onDrop(e, index)
                }}
                style={{
                    width: '100%',
                    cursor: 'grab',
                    ...(isDraggedOver
                        ? {
                              boxShadow:
                                  '0 0 0 2px var(--nve-ref-color-blue-cobalt-600)',
                              transform: 'scale(1.02)',
                          }
                        : {}),
                }}
            >
                <nve-card style={{ width: '100%' }}>
                    <nve-card-content
                        nve-layout="row gap:md align:vertical-center"
                        style={{
                            justifyContent: 'space-between',
                            flexWrap: 'wrap',
                        }}
                    >
                        <div
                            nve-layout="row gap:md align:vertical-center"
                            style={{ flex: '1 1 auto', minWidth: 0 }}
                        >
                            <span style={{ fontSize: '1.5rem' }}>
                                {phaseInfo.icon}
                            </span>
                            <div nve-layout="column gap:xxs">
                                <span nve-text="body lg emphasis">
                                    Phase {index + 1}: {phase.name}
                                </span>
                                <span nve-text="body sm emphasis">
                                    Grouping Strategy: {phaseInfo.name}
                                </span>
                                <span nve-text="body sm muted">
                                    {phaseInfo.description}
                                </span>
                                {phase.phase_type === PHASE_TYPES.RANDOM && (
                                    <span nve-text="body xs muted">
                                        Group size:{' '}
                                        {phase.phase_settings.group_size}
                                        {phase.phase_settings.allow_uneven &&
                                            ' • Allow uneven groups'}
                                    </span>
                                )}
                                {phase.phase_type === PHASE_TYPES.REGEX && (
                                    <span nve-text="body xs muted">
                                        Pattern:{' '}
                                        <code
                                            style={{
                                                fontFamily: 'monospace',
                                                padding:
                                                    '0 var(--nve-ref-space-xxs)',
                                                background:
                                                    'var(--nve-sys-layer-floating-background)',
                                                borderRadius:
                                                    'var(--nve-ref-border-radius-sm)',
                                            }}
                                        >
                                            {phase.phase_settings.pattern}
                                        </code>
                                    </span>
                                )}
                            </div>
                        </div>
                        <div nve-layout="row gap:xs align:vertical-center">
                            <nve-icon-button
                                type="button"
                                draggable={false}
                                icon-name="pencil-square"
                                title="Edit phase"
                                onClick={() => {
                                    return onEdit(index)
                                }}
                            />
                            <nve-icon-button
                                type="button"
                                draggable={false}
                                icon-name="delete"
                                title="Delete phase"
                                interaction="destructive"
                                onClick={() => {
                                    return onDelete(index)
                                }}
                            />
                            <nve-icon
                                name="drag"
                                size="md"
                                style={{
                                    color: 'var(--nve-sys-text-muted-color)',
                                    cursor: 'grab',
                                }}
                                aria-hidden="true"
                            />
                        </div>
                    </nve-card-content>
                </nve-card>
            </div>
        )
    }
)

const DEFAULT_NEW_PHASE = {
    name: 'New Phase',
    phase_type: PHASE_TYPES.RANDOM,
    phase_settings: {},
}

// Phase editor modal (same as before)
const PhaseEditorModal = React.memo(
    ({ isOpen, phase, phaseIndex, onSave, onClose }) => {
        const [editedPhase, setEditedPhase] = useState(() => ({
            ...DEFAULT_NEW_PHASE,
            phase_settings: { ...DEFAULT_NEW_PHASE.phase_settings },
        }))

        // Modal stays mounted when closed; reset draft whenever it opens.
        useEffect(() => {
            if (!isOpen) return
            if (phase) {
                setEditedPhase({ ...phase })
            } else {
                setEditedPhase({
                    ...DEFAULT_NEW_PHASE,
                    phase_settings: { ...DEFAULT_NEW_PHASE.phase_settings },
                })
            }
        }, [isOpen, phase])

        // Prevent body scroll when modal is open
        useEffect(() => {
            if (isOpen) {
                document.body.style.overflow = 'hidden'
                return () => {
                    document.body.style.overflow = 'unset'
                }
            }
        }, [isOpen])

        const handleNameChange = (newName) => {
            setEditedPhase((prev) => {
                return {
                    ...prev,
                    name: newName,
                }
            })
        }

        const handleTypeChange = (newType) => {
            // Reset settings when type changes
            const defaultSettings = {}
            if (newType === PHASE_TYPES.RANDOM) {
                defaultSettings.group_size = 1
                defaultSettings.allow_uneven = false
            } else if (newType === PHASE_TYPES.REGEX) {
                defaultSettings.pattern = ''
                defaultSettings.group_index = 1
            }

            setEditedPhase((prev) => {
                return {
                    ...prev,
                    phase_type: newType,
                    phase_settings: defaultSettings,
                }
            })
        }

        const handleSettingChange = (key, value) => {
            setEditedPhase((prev) => {
                return {
                    ...prev,
                    phase_settings: {
                        ...prev.phase_settings,
                        [key]: value,
                    },
                }
            })
        }

        const handleSave = () => {
            onSave(editedPhase)
        }

        if (!isOpen) return null

        const phaseInfo = PHASE_TYPE_INFO.get(editedPhase.phase_type)
        const phaseTypeRowCount = Math.ceil(PHASE_TYPE_INFO.size / 2)
        const phaseTypeGridRowHeightRem = 4.5

        return ReactDOM.createPortal(
            <div
                style={{
                    position: 'fixed',
                    inset: 0,
                    zIndex: 10000,
                    overflowY: 'auto',
                }}
            >
                <div
                    nve-layout="column pad:md align:center"
                    style={{
                        minHeight: '100vh',
                        justifyContent: 'center',
                    }}
                >
                    <div
                        role="presentation"
                        style={{
                            position: 'fixed',
                            inset: 0,
                            zIndex: 0,
                            background: 'rgba(0, 0, 0, 0.45)',
                        }}
                        onClick={onClose}
                        aria-hidden="true"
                    />

                    <div
                        style={{
                            position: 'relative',
                            zIndex: 1,
                            width: '50vw',
                            maxWidth: '50vw',
                            maxHeight: '70vh',
                            boxSizing: 'border-box',
                            overflowY: 'auto',
                            flexShrink: 0,
                        }}
                    >
                        <nve-card
                            style={{
                                display: 'flex',
                                flexDirection: 'column',
                                width: '100%',
                                boxSizing: 'border-box',
                            }}
                        >
                            <nve-card-header>
                                <h3 nve-text="heading sm semibold">
                                    {phaseIndex !== null
                                        ? `Edit Phase ${phaseIndex + 1}`
                                        : 'Add New Phase'}
                                </h3>
                            </nve-card-header>
                            <nve-card-content nve-layout="column gap:lg">
                                <nve-input style={{ width: '100%' }}>
                                    <label>Phase Name</label>
                                    <input
                                        type="text"
                                        value={editedPhase.name || ''}
                                        onChange={(e) => {
                                            return handleNameChange(
                                                e.target.value
                                            )
                                        }}
                                    />
                                </nve-input>

                                <div nve-layout="column gap:sm">
                                    <span nve-text="body lg">Phase Type</span>
                                    <div
                                        nve-layout="grid gap:sm"
                                        style={{
                                            gridTemplateColumns:
                                                'repeat(2, minmax(0, 1fr))',
                                            gridTemplateRows: `repeat(${phaseTypeRowCount}, 1fr)`,
                                            height: `${
                                                phaseTypeRowCount *
                                                phaseTypeGridRowHeightRem
                                            }rem`,
                                            alignItems: 'stretch',
                                        }}
                                    >
                                        {[...PHASE_TYPE_INFO].map(
                                            ([type, info]) => {
                                                const sel =
                                                    editedPhase.phase_type ===
                                                    type
                                                return (
                                                    <button
                                                        key={type}
                                                        type="button"
                                                        onClick={() => {
                                                            return handleTypeChange(
                                                                type
                                                            )
                                                        }}
                                                        style={{
                                                            boxSizing:
                                                                'border-box',
                                                            width: '100%',
                                                            height: '100%',
                                                            minWidth: 0,
                                                            minHeight: 0,
                                                            margin: 0,
                                                            padding:
                                                                'var(--nve-ref-space-md)',
                                                            textAlign: 'left',
                                                            font: 'inherit',
                                                            cursor: 'pointer',
                                                            borderRadius:
                                                                'var(--nve-ref-border-radius-sm)',
                                                            border: '1px solid var(--nve-ref-border-color-muted)',
                                                            background:
                                                                'var(--nve-sys-interaction-field-background)',
                                                            color: 'var(--nve-sys-interaction-color)',
                                                            display: 'flex',
                                                            alignItems:
                                                                'flex-start',
                                                            justifyContent:
                                                                'flex-start',
                                                            gap: 'var(--nve-ref-space-sm)',
                                                            whiteSpace:
                                                                'normal',
                                                            ...(sel
                                                                ? {
                                                                      boxShadow:
                                                                          '0 0 0 2px var(--nve-ref-color-blue-cobalt-600)',
                                                                  }
                                                                : {}),
                                                        }}
                                                    >
                                                        <span
                                                            style={{
                                                                flexShrink: 0,
                                                                fontSize:
                                                                    '1.25rem',
                                                                lineHeight: 1,
                                                            }}
                                                            aria-hidden
                                                        >
                                                            {info.icon}
                                                        </span>
                                                        <div
                                                            nve-layout="column gap:xxs"
                                                            style={{
                                                                alignItems:
                                                                    'flex-start',
                                                                minWidth: 0,
                                                                minHeight: 0,
                                                                flex: '1 1 auto',
                                                                overflowY:
                                                                    'auto',
                                                            }}
                                                        >
                                                            <span nve-text="body sm emphasis">
                                                                {info.name}
                                                            </span>
                                                            <span nve-text="body xs muted">
                                                                {
                                                                    info.description
                                                                }
                                                            </span>
                                                        </div>
                                                    </button>
                                                )
                                            }
                                        )}
                                    </div>
                                </div>

                                {phaseInfo.hasSettings && (
                                    <div nve-layout="column gap:md">
                                        <h4 nve-text="label emphasis">
                                            Phase Settings
                                        </h4>

                                        {editedPhase.phase_type ===
                                            PHASE_TYPES.RANDOM && (
                                            <>
                                                <nve-input
                                                    style={{ width: '100%' }}
                                                >
                                                    <label>Group Size</label>
                                                    <input
                                                        type="number"
                                                        min="1"
                                                        value={
                                                            editedPhase
                                                                .phase_settings
                                                                .group_size ||
                                                            ''
                                                        }
                                                        onChange={(e) => {
                                                            return handleSettingChange(
                                                                'group_size',
                                                                e.target
                                                                    .value ===
                                                                    ''
                                                                    ? ''
                                                                    : parseInt(
                                                                          e
                                                                              .target
                                                                              .value
                                                                      ) || ''
                                                            )
                                                        }}
                                                        onBlur={(e) => {
                                                            const value =
                                                                parseInt(
                                                                    e.target
                                                                        .value
                                                                )
                                                            if (
                                                                isNaN(value) ||
                                                                value < 1
                                                            ) {
                                                                handleSettingChange(
                                                                    'group_size',
                                                                    1
                                                                )
                                                            } else {
                                                                handleSettingChange(
                                                                    'group_size',
                                                                    value
                                                                )
                                                            }
                                                        }}
                                                    />
                                                    <nve-control-message>
                                                        Number of nodes per
                                                        group
                                                    </nve-control-message>
                                                </nve-input>
                                                <nve-checkbox>
                                                    <label nve-text="body sm">
                                                        Allow uneven groups
                                                    </label>
                                                    <input
                                                        type="checkbox"
                                                        checked={
                                                            editedPhase
                                                                .phase_settings
                                                                .allow_uneven ||
                                                            false
                                                        }
                                                        onChange={(e) => {
                                                            return handleSettingChange(
                                                                'allow_uneven',
                                                                e.target.checked
                                                            )
                                                        }}
                                                    />
                                                    <nve-control-message>
                                                        Allow the last group to
                                                        have fewer nodes than
                                                        specified
                                                    </nve-control-message>
                                                </nve-checkbox>
                                            </>
                                        )}

                                        {editedPhase.phase_type ===
                                            PHASE_TYPES.REGEX && (
                                            <>
                                                <nve-input
                                                    style={{ width: '100%' }}
                                                >
                                                    <label>Regex Pattern</label>
                                                    <input
                                                        type="text"
                                                        value={
                                                            editedPhase
                                                                .phase_settings
                                                                .pattern || ''
                                                        }
                                                        onChange={(e) => {
                                                            return handleSettingChange(
                                                                'pattern',
                                                                e.target.value
                                                            )
                                                        }}
                                                        placeholder="e.g., ^node-(\d+)-.*"
                                                        style={{
                                                            fontFamily:
                                                                'monospace',
                                                        }}
                                                    />
                                                    <nve-control-message>
                                                        Regex pattern with
                                                        capture groups to match
                                                        node names
                                                    </nve-control-message>
                                                </nve-input>
                                                <nve-input
                                                    style={{ width: '100%' }}
                                                >
                                                    <label>Group Index</label>
                                                    <input
                                                        type="number"
                                                        min="1"
                                                        value={
                                                            editedPhase
                                                                .phase_settings
                                                                .group_index ||
                                                            ''
                                                        }
                                                        onChange={(e) => {
                                                            return handleSettingChange(
                                                                'group_index',
                                                                e.target
                                                                    .value ===
                                                                    ''
                                                                    ? ''
                                                                    : parseInt(
                                                                          e
                                                                              .target
                                                                              .value
                                                                      ) || ''
                                                            )
                                                        }}
                                                        onBlur={(e) => {
                                                            const value =
                                                                parseInt(
                                                                    e.target
                                                                        .value
                                                                )
                                                            if (
                                                                isNaN(value) ||
                                                                value < 1
                                                            ) {
                                                                handleSettingChange(
                                                                    'group_index',
                                                                    1
                                                                )
                                                            } else {
                                                                handleSettingChange(
                                                                    'group_index',
                                                                    value
                                                                )
                                                            }
                                                        }}
                                                    />
                                                    <nve-control-message>
                                                        Which capture group to
                                                        use for grouping
                                                        (1-based)
                                                    </nve-control-message>
                                                </nve-input>
                                            </>
                                        )}
                                    </div>
                                )}
                            </nve-card-content>
                            <nve-card-footer>
                                <div
                                    nve-layout="row gap:md"
                                    style={{ justifyContent: 'flex-end' }}
                                >
                                    <nve-button type="button" onClick={onClose}>
                                        Cancel
                                    </nve-button>
                                    <nve-button
                                        type="button"
                                        interaction="emphasis"
                                        disabled={
                                            editedPhase.phase_type ===
                                                PHASE_TYPES.REGEX &&
                                            !editedPhase.phase_settings.pattern
                                        }
                                        onClick={handleSave}
                                    >
                                        {phaseIndex !== null
                                            ? 'Update Phase'
                                            : 'Add Phase'}
                                    </nve-button>
                                </div>
                            </nve-card-footer>
                        </nve-card>
                    </div>
                </div>
            </div>,
            document.body
        )
    }
)

// Confirmation modal component
const ConfirmationModal = React.memo(({ payload, onConfirm, onCancel }) => {
    // Node preview state
    const [nodePreview, setNodePreview] = useState(null)
    const [isLoadingPreview, setIsLoadingPreview] = useState(false)
    const [previewError, setPreviewError] = useState(null)

    // Node conflicts state (locked nodes)
    const [nodeConflicts, setNodeConflicts] = useState(null)
    const [isLoadingConflicts, setIsLoadingConflicts] = useState(false)
    const [conflictsError, setConflictsError] = useState(null)

    // Fetch node preview immediately when modal opens (no debounce)
    useEffect(() => {
        if (payload.node_selection) {
            const fetchNodePreview = async () => {
                setIsLoadingPreview(true)
                setPreviewError(null)

                try {
                    const response = await window.maestro.fetch(
                        withTenant('/screen-test/preview-nodes'),
                        {
                            method: 'POST',
                            headers: {
                                'Content-Type': 'application/json',
                            },
                            body: JSON.stringify(payload.node_selection),
                        }
                    )

                    if (response.ok) {
                        const data = await response.json()
                        setNodePreview(data)
                    } else {
                        const errorText = await response.text()
                        setPreviewError(`Failed to preview nodes: ${errorText}`)
                    }
                } catch (err) {
                    setPreviewError(`Failed to preview nodes: ${err.message}`)
                } finally {
                    setIsLoadingPreview(false)
                }
            }

            fetchNodePreview() // Immediate fetch, no debounce
        }
    }, [payload])

    // Fetch node conflicts (locked nodes) immediately when modal opens
    useEffect(() => {
        if (payload.node_selection) {
            const fetchNodeConflicts = async () => {
                setIsLoadingConflicts(true)
                setConflictsError(null)

                try {
                    const response = await window.maestro.fetch(
                        withTenant('/screen-test/check-node-conflicts'),
                        {
                            method: 'POST',
                            headers: {
                                'Content-Type': 'application/json',
                            },
                            body: JSON.stringify(payload.node_selection),
                        }
                    )

                    if (response.ok) {
                        const data = await response.json()
                        const conflicts = data.conflicts || []
                        setNodeConflicts(conflicts)
                    } else {
                        const errorText = await response.text()
                        console.error(
                            '[Node Conflicts] API Error:',
                            response.status,
                            errorText
                        )
                        setConflictsError(
                            `Failed to check for locked nodes: ${errorText}`
                        )
                    }
                } catch (err) {
                    setConflictsError(
                        `Failed to check for locked nodes: ${err.message}`
                    )
                } finally {
                    setIsLoadingConflicts(false)
                }
            }

            fetchNodeConflicts()
        }
    }, [payload])

    // Prevent body scroll when modal is open
    useEffect(() => {
        document.body.style.overflow = 'hidden'
        return () => {
            document.body.style.overflow = 'unset'
        }
    }, [])

    // Format node selection for display
    const formatNodeSelection = () => {
        if (!payload.node_selection) return ['None']

        const ns = payload.node_selection
        const parts = []

        if (ns.slurm_reservation) {
            parts.push(`Reservation: ${ns.slurm_reservation}`)
        }
        if (ns.node_states && ns.node_states.length > 0) {
            parts.push(`States: ${ns.node_states.join(', ')}`)
        }
        if (ns.hostname_regex) {
            parts.push(`Hostname Regex: ${ns.hostname_regex}`)
        }
        if (ns.target_groups && ns.target_groups.length > 0) {
            parts.push(`Target Groups: ${ns.target_groups.join(', ')}`)
        }
        if (ns.explicit_nodes && ns.explicit_nodes.length > 0) {
            parts.push(`Explicit Nodes: ${ns.explicit_nodes.length} node(s)`)
        }
        if (ns.categories && ns.categories.length > 0) {
            parts.push(`Categories: ${ns.categories.join(', ')}`)
        }

        return parts.length > 0 ? parts : ['Using default node selection']
    }

    const proceedDisabled =
        isLoadingConflicts || (nodeConflicts && nodeConflicts.length > 0)

    return ReactDOM.createPortal(
        <div
            style={{
                position: 'fixed',
                inset: 0,
                zIndex: 10000,
                overflowY: 'auto',
            }}
        >
            <div
                nve-layout="column pad:md align:center"
                style={{
                    minHeight: '100vh',
                    justifyContent: 'center',
                }}
            >
                <div
                    role="presentation"
                    style={{
                        position: 'fixed',
                        inset: 0,
                        zIndex: 0,
                        background: 'rgba(0, 0, 0, 0.45)',
                    }}
                    onClick={onCancel}
                    aria-hidden="true"
                />

                <nve-card
                    style={{
                        position: 'relative',
                        zIndex: 1,
                        width: '100%',
                        maxWidth: '48rem',
                        boxSizing: 'border-box',
                    }}
                >
                    <nve-card-header>
                        <div
                            nve-layout="row gap:sm align:vertical-center"
                            style={{ width: '100%' }}
                        >
                            <nve-icon
                                name="checklist"
                                size="sm"
                                style={{
                                    flexShrink: 0,
                                    color: 'var(--nve-sys-text-muted-color)',
                                }}
                            />
                            <h3
                                nve-text="heading sm semibold"
                                style={{ margin: 0 }}
                            >
                                Confirm Screen Test Configuration
                            </h3>
                        </div>
                        <p
                            nve-text="body sm muted"
                            style={{
                                marginTop: 'var(--nve-ref-space-sm)',
                            }}
                        >
                            Do you want to proceed with starting the screen test
                            with this configuration?
                        </p>
                    </nve-card-header>

                    <nve-card-content nve-layout="column gap:lg">
                        {isLoadingConflicts && (
                            <nve-card
                                container="flat"
                                style={{ width: '100%' }}
                            >
                                <nve-card-content
                                    nve-layout="row gap:sm align:vertical-center"
                                    nve-text="body sm muted"
                                >
                                    <nve-progress-ring
                                        size="xs"
                                        status="accent"
                                    />
                                    Checking for locked nodes...
                                </nve-card-content>
                            </nve-card>
                        )}

                        {conflictsError && (
                            <nve-alert status="danger">
                                <span nve-text="body sm">{conflictsError}</span>
                            </nve-alert>
                        )}

                        {!isLoadingConflicts && (
                            <NodeConflictsPanel conflicts={nodeConflicts} />
                        )}

                        <div nve-layout="column gap:lg">
                            <nve-card style={{ width: '100%' }}>
                                <nve-card-header>
                                    <div
                                        nve-layout="row gap:sm align:vertical-center"
                                        style={{ width: '100%' }}
                                    >
                                        <nve-icon
                                            name="layers"
                                            size="sm"
                                            style={{
                                                flexShrink: 0,
                                                color: 'var(--nve-sys-text-muted-color)',
                                            }}
                                        />
                                        <h4
                                            nve-text="label emphasis"
                                            style={{ margin: 0 }}
                                        >
                                            Workflow Configuration
                                        </h4>
                                    </div>
                                </nve-card-header>
                                <nve-card-content nve-layout="column gap:sm">
                                    <SummaryField label="Script:">
                                        {payload.script_name}
                                    </SummaryField>
                                    <SummaryField label="Entrypoint:">
                                        {payload.entrypoint_name}
                                    </SummaryField>
                                    <SummaryField label="Max Parallel Tests:">
                                        {payload.max_parallel_tests}
                                    </SummaryField>
                                    {payload.custom_workflow_id_prefix && (
                                        <SummaryField label="Workflow ID Prefix:">
                                            {payload.custom_workflow_id_prefix}
                                        </SummaryField>
                                    )}
                                    {payload.tags &&
                                        payload.tags.length > 0 && (
                                            <SummaryField label="Tags:">
                                                <div
                                                    nve-layout="row gap:sm align:wrap"
                                                    style={{ minWidth: 0 }}
                                                >
                                                    {payload.tags.map(
                                                        (tag, tagIdx) => {
                                                            return (
                                                                <nve-tag
                                                                    key={`${tag}-${tagIdx}`}
                                                                    color="blue-cobalt"
                                                                >
                                                                    <span
                                                                        nve-text="body sm"
                                                                        style={{
                                                                            fontFamily:
                                                                                'monospace',
                                                                        }}
                                                                    >
                                                                        {tag}
                                                                    </span>
                                                                </nve-tag>
                                                            )
                                                        }
                                                    )}
                                                </div>
                                            </SummaryField>
                                        )}
                                </nve-card-content>
                            </nve-card>

                            <nve-card style={{ width: '100%' }}>
                                <nve-card-header>
                                    <div
                                        nve-layout="row gap:sm align:vertical-center"
                                        style={{ width: '100%' }}
                                    >
                                        <nve-icon
                                            name="columns"
                                            size="sm"
                                            style={{
                                                flexShrink: 0,
                                                color: 'var(--nve-sys-text-muted-color)',
                                            }}
                                        />
                                        <h4
                                            nve-text="label emphasis"
                                            style={{ margin: 0 }}
                                        >
                                            Node Selection
                                        </h4>
                                    </div>
                                </nve-card-header>
                                <nve-card-content nve-layout="column gap:md">
                                    <div nve-layout="column gap:xs">
                                        {formatNodeSelection().map(
                                            (item, idx) => {
                                                return (
                                                    <div
                                                        key={idx}
                                                        nve-text="body sm"
                                                    >
                                                        • {item}
                                                    </div>
                                                )
                                            }
                                        )}
                                    </div>
                                    <NodePreviewPanel
                                        nodeSelection={payload.node_selection}
                                        visible={true}
                                        preview={nodePreview}
                                        isLoading={isLoadingPreview}
                                        error={previewError}
                                    />
                                </nve-card-content>
                            </nve-card>

                            <nve-card style={{ width: '100%' }}>
                                <nve-card-header>
                                    <div
                                        nve-layout="row gap:sm align:vertical-center"
                                        style={{ width: '100%' }}
                                    >
                                        <nve-icon
                                            name="rectangle-stack-vertical"
                                            size="sm"
                                            style={{
                                                flexShrink: 0,
                                                color: 'var(--nve-sys-text-muted-color)',
                                            }}
                                        />
                                        <h4
                                            nve-text="label emphasis"
                                            style={{ margin: 0 }}
                                        >
                                            Test Phases (
                                            {payload.fixed_phase_configs
                                                ?.length || 0}
                                            )
                                        </h4>
                                    </div>
                                </nve-card-header>
                                <nve-card-content nve-layout="column gap:sm">
                                    {(payload.fixed_phase_configs || []).map(
                                        (phase, idx) => {
                                            /** @type {{ name: string; description: string; icon: string; hasSettings: boolean }} */
                                            const phaseInfo =
                                                PHASE_TYPE_INFO.get(
                                                    phase.phase_type
                                                )

                                            return (
                                                <nve-card
                                                    key={idx}
                                                    container="flat"
                                                    style={{ width: '100%' }}
                                                >
                                                    <nve-card-content nve-layout="column gap:xs">
                                                        <div nve-layout="row gap:sm align:vertical-center">
                                                            <span
                                                                style={{
                                                                    fontSize:
                                                                        '1.125rem',
                                                                }}
                                                            >
                                                                {phaseInfo?.icon ||
                                                                    '📋'}
                                                            </span>
                                                            <div
                                                                nve-layout="column gap:xxs"
                                                                style={{
                                                                    flex: '1 1 auto',
                                                                    minWidth: 0,
                                                                }}
                                                            >
                                                                <span nve-text="body sm emphasis">
                                                                    {phase.name}
                                                                </span>
                                                                <span nve-text="body xs muted">
                                                                    {phaseInfo?.name ||
                                                                        phase.phase_type}
                                                                </span>
                                                            </div>
                                                        </div>
                                                        {phase.phase_settings &&
                                                            Object.keys(
                                                                phase.phase_settings
                                                            ).length > 0 && (
                                                                <span nve-text="body xs muted">
                                                                    Settings:{' '}
                                                                    {JSON.stringify(
                                                                        phase.phase_settings
                                                                    )}
                                                                </span>
                                                            )}
                                                    </nve-card-content>
                                                </nve-card>
                                            )
                                        }
                                    )}
                                </nve-card-content>
                            </nve-card>

                            {payload.sieve_config?.sieve_enabled && (
                                <nve-card style={{ width: '100%' }}>
                                    <nve-card-header>
                                        <div
                                            nve-layout="row gap:sm align:vertical-center"
                                            style={{ width: '100%' }}
                                        >
                                            <nve-icon
                                                name="filter"
                                                size="sm"
                                                style={{
                                                    flexShrink: 0,
                                                    color: 'var(--nve-sys-text-muted-color)',
                                                }}
                                            />
                                            <h4
                                                nve-text="label emphasis"
                                                style={{ margin: 0 }}
                                            >
                                                Sieve Configuration
                                            </h4>
                                        </div>
                                    </nve-card-header>
                                    <nve-card-content nve-layout="column gap:sm">
                                        <SummaryField label="Minimum Group Size:">
                                            {
                                                payload.sieve_config
                                                    .minimum_group_size
                                            }
                                        </SummaryField>
                                        <SummaryField label="Max Node Attempts:">
                                            {
                                                payload.sieve_config
                                                    .max_node_attempts
                                            }
                                        </SummaryField>
                                    </nve-card-content>
                                </nve-card>
                            )}

                            {payload.launch_args &&
                                Object.keys(payload.launch_args).length > 0 && (
                                    <nve-card style={{ width: '100%' }}>
                                        <nve-card-header>
                                            <div
                                                nve-layout="row gap:sm align:vertical-center"
                                                style={{ width: '100%' }}
                                            >
                                                <nve-icon
                                                    name="tag"
                                                    size="sm"
                                                    style={{
                                                        flexShrink: 0,
                                                        color: 'var(--nve-sys-text-muted-color)',
                                                    }}
                                                />
                                                <h4
                                                    nve-text="label emphasis"
                                                    style={{ margin: 0 }}
                                                >
                                                    Launch Arguments
                                                </h4>
                                            </div>
                                        </nve-card-header>
                                        <nve-card-content nve-layout="column gap:sm">
                                            {Object.entries(payload.launch_args)
                                                .sort(([a], [b]) => {
                                                    return a.localeCompare(b)
                                                })
                                                .map(([key, value]) => {
                                                    return (
                                                        <SummaryField
                                                            key={key}
                                                            label={`${key}:`}
                                                        >
                                                            {typeof value ===
                                                            'object'
                                                                ? JSON.stringify(
                                                                      value
                                                                  )
                                                                : String(value)}
                                                        </SummaryField>
                                                    )
                                                })}
                                        </nve-card-content>
                                    </nve-card>
                                )}
                        </div>
                    </nve-card-content>

                    <nve-card-footer>
                        <div
                            nve-layout="row gap:md"
                            style={{ justifyContent: 'flex-end' }}
                        >
                            <nve-button type="button" onClick={onCancel}>
                                Cancel
                            </nve-button>
                            <nve-button
                                type="button"
                                interaction="emphasis"
                                disabled={proceedDisabled}
                                title={
                                    nodeConflicts && nodeConflicts.length > 0
                                        ? 'Cannot proceed while nodes are locked'
                                        : ''
                                }
                                onClick={onConfirm}
                            >
                                {isLoadingConflicts ? (
                                    <span
                                        style={{
                                            display: 'inline-flex',
                                            alignItems: 'center',
                                            gap: 'var(--nve-ref-space-sm)',
                                        }}
                                    >
                                        <nve-progress-ring
                                            size="xs"
                                            status="accent"
                                        />
                                        Checking Nodes...
                                    </span>
                                ) : (
                                    <span
                                        style={{
                                            display: 'inline-flex',
                                            alignItems: 'center',
                                            gap: 'var(--nve-ref-space-sm)',
                                        }}
                                    >
                                        <nve-icon
                                            name="lightning-bolt"
                                            size="sm"
                                        />
                                        Proceed with Screen Test
                                    </span>
                                )}
                            </nve-button>
                        </div>
                    </nve-card-footer>
                </nve-card>
            </div>
        </div>,
        document.body
    )
})

// Main form app
function ScreenTestFormApp() {
    // Parse configuration from HTML data attributes
    const rootElement = document.getElementById('screen-test-form-root')

    const availableEntrypoints =
        JSON.parse(
            rootElement?.getAttribute('data-available-entrypoints') || '[]'
        ) || []
    const defaultMaxParallel = parseInt(
        rootElement?.getAttribute('data-default-max-parallel') || '50'
    )
    const maxParallelCap = parseInt(
        rootElement?.getAttribute('data-max-parallel-cap') || '5000'
    )
    const defaultRetries = parseInt(
        rootElement?.getAttribute('data-default-retries') || '3'
    )
    const temporalUIBasePath =
        rootElement?.getAttribute('data-temporal-ui-base-path') || ''

    const availableReservations =
        JSON.parse(
            rootElement.getAttribute('data-available-reservations') || '[]'
        ) || []

    // Gate for the SLURM node-selection UI; false when the deployment has no
    // slurm module wired (SlurmProvider is an optional dependency).
    const slurmAvailable =
        rootElement?.getAttribute('data-slurm-available') === 'true'

    const availableCategories =
        JSON.parse(
            rootElement?.getAttribute('data-available-categories') || '[]'
        ) || []

    // Gate for the category node-selection UI (today powered by BCM
    // categories), driven by the category_selection_enabled module config flag
    // (default false). Read from a dedicated attribute so the form does not
    // depend on the ModuleConfig struct's JSON field names.
    const categorySelectionEnabled =
        rootElement?.getAttribute('data-category-selection-enabled') === 'true'

    const maxTagsPerRun = parseInt(
        rootElement?.getAttribute('data-max-tags') || '16'
    )

    // initialize the phase type map, supplying any configured exclusions.
    // Read from a dedicated attribute so the form does not depend on the
    // ModuleConfig struct's JSON field names. Go encodes a nil slice as null.

    /** @type string[] */
    const excludedPhaseTypes =
        JSON.parse(
            rootElement?.getAttribute('data-disabled-grouping-strategies') ||
                '[]'
        ) ?? []
    initPhaseTypeInfo(excludedPhaseTypes)

    // Form state
    const [selectedEntrypoint, setSelectedEntrypoint] = useState('')
    const [scriptName, setScriptName] = useState('')
    const [entrypointName, setEntrypointName] = useState('')
    const [maxParallelTests, setMaxParallelTests] = useState(defaultMaxParallel)
    const [phases, setPhases] = useState([])
    const [sieveEnabled, setSieveEnabled] = useState(false)
    const [minGroupSize, setMinGroupSize] = useState(1)
    const [maxNodeAttempts, setMaxNodeAttempts] = useState(5)
    const [customWorkflowIDPrefix, setCustomWorkflowIDPrefix] = useState('')

    // Tags state
    const [tags, setTags] = useState([]) // array of strings

    // Node selection state
    const [nodeSelectionMode, setNodeSelectionMode] = useState(
        slurmAvailable
            ? NODE_SELECTION_MODES.SLURM
            : NODE_SELECTION_MODES.EXPLICIT
    )

    // Set Validation Workflow mode (default to latest script)
    const [validationWorkflowMode, setValidationWorkflowMode] = useState(
        VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT
    )

    // Set Script ID (input value for explicit-script-id mode)
    const [scriptId, setScriptId] = useState('')
    // Result of script ID lookup: script metadata + entrypoints; null when not yet searched or cleared
    const [scriptIdLookupResult, setScriptIdLookupResult] = useState(null)
    // Set when entrypoints have been fetched for the current Script ID
    const [
        hasSearchedEntrypointsByScriptId,
        setHasSearchedScriptInfoByScriptId,
    ] = useState(false)
    // True while the entrypoints-by-script-ID request is in flight (avoids showing "No entrypoints found" before response)
    const [isLoadingEntrypointsByScriptId, setIsLoadingScriptInfoByScriptId] =
        useState(false)

    const [nodeSelection, setNodeSelection] = useState({
        slurm_reservation: '',
        node_states: [],
        explicit_nodes: [],
        hostname_regex: '',
        regex_group_index: 1,
        target_groups: [],
        categories: [],
    })
    // Raw target groups store the comma separated string of target groups which will then be processed into an array.
    // This is used to allow free typing of target groups without immediate processing.
    const [rawTargetGroups, setRawTargetGroups] = useState('')
    // Raw SLURM reservation holds the selected reservation so it can be pre-populated on clone (same pattern as rawExplicitNodes).
    const [rawSlurmReservation, setRawSlurmReservation] = useState('')
    // Raw explicit nodes store the newline separated string of explicit nodes which will then be processed into an array.
    // This is used to allow free typing of explicit nodes without immediate processing.
    const [rawExplicitNodes, setRawExplicitNodes] = useState('')
    const [showNodePreview, setShowNodePreview] = useState(false)

    // UI state
    const [showPhaseEditor, setShowPhaseEditor] = useState(false)
    const [editingPhase, setEditingPhase] = useState(null)
    const [editingPhaseIndex, setEditingPhaseIndex] = useState(null)
    const [draggedOverIndex, setDraggedOverIndex] = useState(null)
    const [isSubmitting, setIsSubmitting] = useState(false)
    const [error, setError] = useState(null)
    const [confirmationPayload, setConfirmationPayload] = useState(null)
    const [validationErrors, setValidationErrors] = useState({
        entrypoint: false,
        tags: false,
        nodeSelection: false,
    })

    // Ref for error message to scroll into view
    const errorMessageRef = useRef(null)
    const scriptIdSearchDebounceRef = useRef(null)
    const validationWorkflowSectionRef = useRef(null)
    const nodeSelectionSectionRef = useRef(null)
    const tagsSectionRef = useRef(null)

    // Predefined launch arguments state (from entrypoint config)
    const [predefinedLaunchArgs, setPredefinedLaunchArgs] = useState({}) // { argName: value }

    // Helper function to set default phase configuration
    const setDefaultPhaseConfig = () => {
        setPhases(DEFAULT_PHASE_CONFIG)
    }

    // Initialize form: parse clone config if present, otherwise set defaults
    useEffect(() => {
        if (!rootElement) {
            return
        }
        const cloneConfigAttr = rootElement.getAttribute('data-clone-config')

        try {
            const cloneConfig =
                cloneConfigAttr && cloneConfigAttr !== 'null'
                    ? JSON.parse(cloneConfigAttr)
                    : null

            if (!cloneConfig) {
                setDefaultPhaseConfig()
                return
            }

            // Set Validation Workflow mode
            if (cloneConfig.script_id) {
                setValidationWorkflowMode(
                    VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                )
                const idStr = (
                    typeof cloneConfig.script_id === 'string'
                        ? cloneConfig.script_id
                        : (cloneConfig.script_id?.toString?.() ?? '')
                ).trim()
                setScriptId(idStr)
                fetchScriptInfoByScriptId(idStr)
            } else {
                setValidationWorkflowMode(
                    VALIDATION_WORKFLOW_MODES.LATEST_SCRIPT
                )
            }

            // Set script and entrypoint
            if (cloneConfig.script_name && cloneConfig.entrypoint_name) {
                setScriptName(cloneConfig.script_name)
                setEntrypointName(cloneConfig.entrypoint_name)

                // In Explicit Script ID mode the list compares selectedEntrypoint to ep.Name only
                if (cloneConfig.script_id) {
                    setSelectedEntrypoint(cloneConfig.entrypoint_name)
                } else {
                    setSelectedEntrypoint(
                        `${cloneConfig.script_name}:${cloneConfig.entrypoint_name}`
                    )
                }
            }

            // Set max parallel tests
            if (cloneConfig.max_parallel_tests) {
                setMaxParallelTests(cloneConfig.max_parallel_tests)
            }

            // Set phases from clone config, or default if not present
            if (
                cloneConfig.fixed_phase_configs &&
                Array.isArray(cloneConfig.fixed_phase_configs) &&
                cloneConfig.fixed_phase_configs.length > 0
            ) {
                setPhases(cloneConfig.fixed_phase_configs)
            } else {
                // Clone config exists but has no phases - use default
                setDefaultPhaseConfig()
            }

            // Set sieve config
            if (cloneConfig.sieve_config) {
                setSieveEnabled(cloneConfig.sieve_config.sieve_enabled || false)
                if (cloneConfig.sieve_config.minimum_group_size) {
                    setMinGroupSize(cloneConfig.sieve_config.minimum_group_size)
                }
                if (cloneConfig.sieve_config.max_node_attempts) {
                    setMaxNodeAttempts(
                        cloneConfig.sieve_config.max_node_attempts
                    )
                }
            }

            // Set launch args
            if (cloneConfig.launch_args) {
                setPredefinedLaunchArgs(cloneConfig.launch_args)
            }

            // Set tags
            if (cloneConfig.tags && Array.isArray(cloneConfig.tags)) {
                setTags(cloneConfig.tags)
            }

            // Set node selection (if included in clone)
            if (cloneConfig.node_selection) {
                const ns = cloneConfig.node_selection

                // Determine node selection mode: categories and SLURM are both
                // optional modes, so anything that matches neither — including a
                // clone whose original mode has since been disabled — falls back
                // to explicit selection, the default.
                if (
                    ns.categories &&
                    ns.categories.length > 0 &&
                    categorySelectionEnabled
                ) {
                    setNodeSelectionMode(NODE_SELECTION_MODES.CATEGORY)
                } else if (
                    slurmAvailable &&
                    (ns.slurm_reservation ||
                        (ns.node_states && ns.node_states.length > 0))
                ) {
                    setNodeSelectionMode(NODE_SELECTION_MODES.SLURM)
                    // Set raw SLURM reservation so the dropdown is pre-populated on clone (same pattern as setRawExplicitNodes / setRawTargetGroups)
                    setRawSlurmReservation(ns.slurm_reservation || '')
                } else {
                    setNodeSelectionMode(NODE_SELECTION_MODES.EXPLICIT)
                    setRawExplicitNodes((ns.explicit_nodes || []).join('\n'))
                }

                // Set node selection fields
                setNodeSelection({
                    slurm_reservation: slurmAvailable
                        ? ns.slurm_reservation || ''
                        : '',
                    node_states: slurmAvailable ? ns.node_states || [] : [],
                    explicit_nodes: ns.explicit_nodes || [],
                    hostname_regex: ns.hostname_regex || '',
                    regex_group_index:
                        ns.regex_group_index !== undefined
                            ? ns.regex_group_index
                            : 1,
                    target_groups: ns.target_groups || [],
                    categories: categorySelectionEnabled
                        ? ns.categories || []
                        : [],
                })

                // Set raw target groups
                if (ns.target_groups && ns.target_groups.length > 0) {
                    setRawTargetGroups(ns.target_groups.join(', '))
                }
            }
        } catch (err) {
            console.error('Failed to parse clone config:', err)
            setError(
                `Failed to load clone configuration. The form will start with default settings. Error: ${err.message}`
            )
            setDefaultPhaseConfig()
        }
        // TODO: this rule was ignored because it didn't exist when this code was written, but this code should be fixed and tested so we don't have to ignore the rule

        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [])

    // Drag and drop
    const draggedItemIndex = useRef(null)

    const handleDragStart = (e, index) => {
        draggedItemIndex.current = index
        if (e.dataTransfer) {
            e.dataTransfer.effectAllowed = 'move'
            try {
                e.dataTransfer.setData('text/plain', String(index))
            } catch {
                // setData may throw in some environments
            }
        }
    }

    const handleDragOver = (e, index) => {
        e.preventDefault()
        setDraggedOverIndex(index)
    }

    const handleDrop = (e, dropIndex) => {
        e.preventDefault()
        const dragIndex = draggedItemIndex.current

        if (dragIndex !== null && dragIndex !== dropIndex) {
            const newPhases = [...phases]
            const [draggedItem] = newPhases.splice(dragIndex, 1)
            newPhases.splice(dropIndex, 0, draggedItem)
            setPhases(newPhases)
        }

        setDraggedOverIndex(null)
        draggedItemIndex.current = null
    }

    const handleDragLeave = () => {
        setDraggedOverIndex(null)
    }

    // Phase management
    const handleAddPhase = () => {
        setEditingPhase(null)
        setEditingPhaseIndex(null)
        setShowPhaseEditor(true)
    }

    const handleEditPhase = (index) => {
        setEditingPhase(phases[index])
        setEditingPhaseIndex(index)
        setShowPhaseEditor(true)
    }

    const handleDeletePhase = (index) => {
        setPhases(
            phases.filter((_, i) => {
                return i !== index
            })
        )
    }

    const handleSavePhase = (phase) => {
        if (editingPhaseIndex !== null) {
            // Update existing
            const newPhases = [...phases]
            newPhases[editingPhaseIndex] = phase
            setPhases(newPhases)
        } else {
            // Add new
            setPhases([...phases, phase])
        }
        setShowPhaseEditor(false)
    }

    // Entrypoint selection
    const handleEntrypointChange = (value) => {
        setSelectedEntrypoint(value)

        // If value is empty, clear scriptName and entrypointName
        if (!value || value === '') {
            setScriptName('')
            setEntrypointName('')
            return
        }

        const selected = availableEntrypoints.find((ep) => {
            return ep.Script === value
        })
        if (selected) {
            setScriptName(selected.ScriptName)
            setEntrypointName(selected.Name)
            if (selected.PresetConfig && selected.PresetConfig.phases) {
                const presetPhases = selected.PresetConfig.phases
                const { allowedPresetPhases, removedPresetPhases } =
                    filterPresetPhases(presetPhases, excludedPhaseTypes)

                setPhases(allowedPresetPhases)

                if (removedPresetPhases.length > 0) {
                    const removedNames = removedPresetPhases
                        .map(
                            (phase) =>
                                _PHASE_TYPE_INFO_OPTIONS[phase.phase_type]
                                    ?.name ?? phase.phase_type
                        )
                        .join(', ')
                    window.maestro.displayNotification({
                        title: 'Some preset phases were removed',
                        description: `The following grouping strategies are disabled by configuration in this environment: ${removedNames}.`,
                        type: 'warning',
                    })
                }
            }
            const presetMaxParallelTests =
                selected?.PresetConfig?.max_parallel_tests
            if (presetMaxParallelTests && presetMaxParallelTests > 0) {
                setMaxParallelTests(
                    Math.min(presetMaxParallelTests, maxParallelCap)
                )
            } else {
                setMaxParallelTests(defaultMaxParallel)
            }

            // Initialize predefined launch args with default values
            const initialLaunchArgs = {}
            if (
                selected.LaunchArgsConfig &&
                Array.isArray(selected.LaunchArgsConfig)
            ) {
                selected.LaunchArgsConfig.forEach((launchArg) => {
                    // Use the actual default value if provided, otherwise use type-based default
                    initialLaunchArgs[launchArg.name] =
                        launchArg.default !== undefined &&
                        launchArg.default !== null
                            ? launchArg.default
                            : getDefaultValueForType(launchArg.type)
                })
            }
            setPredefinedLaunchArgs(initialLaunchArgs)
        }
    }

    // Filter preset phases based on excluded phase types
    function filterPresetPhases(presetPhases, excludedPhaseTypes) {
        const allowedPresetPhases = []
        const removedPresetPhases = []

        for (const phase of presetPhases) {
            if (excludedPhaseTypes.includes(phase.phase_type)) {
                removedPresetPhases.push(phase)
            } else {
                allowedPresetPhases.push(phase)
            }
        }
        return { allowedPresetPhases, removedPresetPhases }
    }

    // Helper function to get default value based on type
    const getDefaultValueForType = (type) => {
        switch (type) {
            case 'boolean':
                return false
            case 'number':
                return 0
            case 'string':
            default:
                return ''
        }
    }

    // Node selection update
    const updateNodeSelection = (field, value) => {
        setNodeSelection((prev) => {
            return {
                ...prev,
                [field]: value,
            }
        })
    }

    // Predefined launch arguments management
    const updatePredefinedLaunchArg = (name, value, type) => {
        let convertedValue = value

        // Auto-convert value based on type
        if (type === 'number') {
            convertedValue =
                value === '' ? 0 : isNaN(Number(value)) ? 0 : Number(value)
        } else if (type === 'boolean') {
            convertedValue = value === 'true' || value === true
        } else {
            convertedValue = String(value).trim()
        }

        setPredefinedLaunchArgs((prev) => {
            return {
                ...prev,
                [name]: convertedValue,
            }
        })
    }

    // fetch script info (entrypoints, name, created_at, created_by, tags) by script ID
    const fetchScriptInfoByScriptId = async (scriptIdParam) => {
        const id = (scriptIdParam ?? '').trim()
        if (!id) return

        setIsLoadingScriptInfoByScriptId(true)
        try {
            const resp = await window.maestro.fetch(
                withTenant(
                    `/screen-test/scripts/${encodeURIComponent(id)}/entrypoints`
                )
            )
            if (!resp.ok) {
                setScriptIdLookupResult({ script: null, entrypoints: [] })
                throw new Error(
                    `Failed to fetch available entrypoints by script ID: ${resp.statusText}`
                )
            }
            const data = await resp.json()
            let script = null
            if (data.length > 0 && data[0].Script) {
                const s = data[0].Script
                script = {
                    scriptId: id,
                    name: s.name ?? s.Name ?? '',
                    createdAt: s.created_at ?? s.CreatedAt ?? '',
                    createdBy: s.created_by ?? s.CreatedBy ?? '',
                    tags: s.tags ?? s.Tags ?? [],
                }
            }
            setScriptIdLookupResult({ script, entrypoints: data })
        } finally {
            setIsLoadingScriptInfoByScriptId(false)

            // Whether the API call was successful or not,
            // set the flag to true to either show the entrypoints or show the error message
            setHasSearchedScriptInfoByScriptId(true)
        }
    }

    // Clear all script-ID–related state
    const clearScriptIdSectionState = () => {
        setSelectedEntrypoint('')
        setEntrypointName('')
        setScriptId('')
        setHasSearchedScriptInfoByScriptId(false)
        setIsLoadingScriptInfoByScriptId(false)
        setScriptIdLookupResult(null)
    }

    // Validation function that can be called from submit or button click
    const validateRequiredFields = () => {
        // Reset validation errors
        const newValidationErrors = {
            entrypoint: false,
            tags: false,
            nodeSelection: false,
        }

        // Validate required fields (effectiveScriptName: latest-script dropdown or explicit lookup result)
        const effectiveScriptName =
            validationWorkflowMode ===
            VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                ? (scriptIdLookupResult?.script?.name ?? '')
                : scriptName
        if (!effectiveScriptName || !entrypointName) {
            newValidationErrors.entrypoint = true
        }

        if (!tags || tags.length === 0) {
            newValidationErrors.tags = true
        }

        if (
            nodeSelection.explicit_nodes.length === 0 &&
            nodeSelection.slurm_reservation === '' &&
            nodeSelection.categories.length === 0
        ) {
            newValidationErrors.nodeSelection = true
        }

        // Set validation errors
        setValidationErrors(newValidationErrors)

        // If there are validation errors, show error message and scroll to first invalid section
        if (
            newValidationErrors.entrypoint ||
            newValidationErrors.tags ||
            newValidationErrors.nodeSelection
        ) {
            setError('Please provide all the mandatory fields')
            window.maestro?.displayError({
                title: 'Please provide all the mandatory fields',
            })
            // Scroll to first section that has an error (order: Validation Workflow, Node Selection, Tags)
            const scrollTarget = newValidationErrors.entrypoint
                ? validationWorkflowSectionRef.current
                : newValidationErrors.nodeSelection
                  ? nodeSelectionSectionRef.current
                  : newValidationErrors.tags
                    ? tagsSectionRef.current
                    : null
            setTimeout(() => {
                if (scrollTarget) {
                    scrollTarget.scrollIntoView({
                        behavior: 'smooth',
                        block: 'start',
                    })
                } else if (errorMessageRef.current) {
                    errorMessageRef.current.scrollIntoView({
                        behavior: 'smooth',
                        block: 'start',
                    })
                }
            }, 100)
            return true // Has validation errors
        }

        return false // No validation errors
    }

    // Form submission - show confirmation modal
    const handleSubmit = (e) => {
        e.preventDefault()

        if (showPhaseEditor) {
            // Prevent submission when modal is open
            return
        }

        // Validate required fields
        if (validateRequiredFields()) {
            return
        }

        if ((phases || []).length === 0) {
            setError('Please add at least one test phase')
            return
        }

        setError(null)

        const nodeSelectionConfig = buildNodeSelectionApiPayload(
            nodeSelectionMode,
            nodeSelection
        )

        // Use predefined launch args as the launch arguments
        const launchArgsObject = { ...predefinedLaunchArgs }

        const effectiveScriptName =
            validationWorkflowMode ===
            VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                ? (scriptIdLookupResult?.script?.name ?? '')
                : scriptName
        const payload = {
            script_name: effectiveScriptName,
            entrypoint_name: entrypointName,
            node_selection: nodeSelectionConfig,
            max_parallel_tests:
                parseInt(maxParallelTests) || defaultMaxParallel,
            fixed_phase_configs: phases,
            sieve_config: sieveEnabled
                ? {
                      sieve_enabled: true,
                      minimum_group_size: parseInt(minGroupSize) || 1,
                      max_node_attempts: parseInt(maxNodeAttempts) || 5,
                  }
                : null,
            launch_args:
                Object.keys(launchArgsObject).length > 0
                    ? launchArgsObject
                    : null,
            custom_workflow_id_prefix: customWorkflowIDPrefix || null,
            tags: tags.length > 0 ? tags : null,
            script_id:
                validationWorkflowMode ===
                VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
                    ? (scriptId ?? '').trim() || null
                    : null,
        }

        // Store payload to show confirmation modal
        setConfirmationPayload(payload)
    }

    // Actual submission after confirmation
    const handleConfirmedSubmit = async () => {
        if (!confirmationPayload) {
            return
        }

        setIsSubmitting(true)
        setConfirmationPayload(null)

        try {
            const response = await window.maestro.fetch(
                withTenant('/screen-test/start'),
                {
                    method: 'POST',
                    headers: {
                        'Content-Type': 'application/json',
                    },
                    body: JSON.stringify(confirmationPayload),
                }
            )

            if (response.ok) {
                const data = await response.json()
                const workflowId = data.workflow_id
                const workflowStatusUrl = withTenant(
                    `/screen-test/status/${workflowId}`
                )
                const maxAttempts = 10
                const delayMs = 400

                // Poll status until it appears in DB (avoids 500 error on the status page)
                const statusResponse = await (async () => {
                    // Wait for initial delay
                    await new Promise((r) => setTimeout(r, delayMs))

                    // Poll for status until it appears in DB until max attempts are reached
                    for (let attempt = 1; attempt <= maxAttempts; attempt++) {
                        const res =
                            // eslint-disable-next-line no-await-in-loop -- sequential polling; each attempt depends on the previous
                            await window.maestro.fetch(workflowStatusUrl)
                        if (res.ok) return res
                        if (attempt < maxAttempts) {
                            // eslint-disable-next-line no-await-in-loop
                            await new Promise((r) => setTimeout(r, delayMs))
                        }
                    }
                    return null
                })()

                if (statusResponse?.ok) {
                    window.location.href = workflowStatusUrl
                } else {
                    const errorMessage = await statusResponse.text()
                    setError(`Failed to load workflow status: ${errorMessage}`)

                    // Show error notification
                    window.maestro.displayNotification({
                        title: 'Failed to load workflow status',
                        description: `Failed to load workflow status for workflow ID: ${workflowId}. Try refreshing the page. If the problem persists, navigate to the screen test run list page to check if the workflow was started successfully.`,
                        type: 'error',
                    })
                    setIsSubmitting(false)
                }
            } else {
                const errorText = await response.text()
                setError(`Failed to start workflow: ${errorText}`)
                window.maestro.displayNotification({
                    title: 'Failed to start workflow',
                    description: errorText,
                    type: 'error',
                })
                setIsSubmitting(false)
            }
        } catch (err) {
            setError(`Failed to start workflow: ${err.message}`)
            setIsSubmitting(false)
        }
    }

    // Copy phases configuration to the clipboard
    const handleCopyPhases = () => {
        const phasesConfig = JSON.stringify({ phases: phases }, null, 2)
        navigator.clipboard
            .writeText(phasesConfig)
            .then(() => {
                // Phases configuration copied to clipboard successfully
            })
            .catch((err) => {
                console.error('Failed to copy phases configuration:', err)
            })
    }
    // Handle case where root element is not found
    if (!rootElement) {
        return (
            <div
                nve-layout="column align:center pad:xl"
                style={{
                    height: '100%',
                    justifyContent: 'center',
                    background: 'var(--nve-sys-layer-canvas-background)',
                }}
            >
                <nve-alert status="danger">
                    <span nve-text="body">
                        Error: Application root element not found
                    </span>
                </nve-alert>
            </div>
        )
    }

    if ((availableEntrypoints || []).length === 0) {
        return (
            <ScreenFormShell>
                <ScreenFormBreadcrumb />
                <main
                    style={{
                        flex: '1 1 auto',
                        overflowY: 'auto',
                    }}
                    nve-layout="column align:center pad:xl"
                >
                    <div
                        nve-layout="column gap:lg align:center"
                        style={{ maxWidth: '36rem', textAlign: 'center' }}
                    >
                        <nve-icon
                            name="document"
                            size="lg"
                            style={{
                                color: 'var(--nve-sys-text-muted-color)',
                            }}
                        />
                        <h2 nve-text="heading sm semibold">
                            No Screen Test Workflows Registered
                        </h2>
                        <p nve-text="body muted">
                            Get started by registering a Screen Test validation
                            workflow in your Starlark scripts.
                        </p>
                        <nve-card
                            container="flat"
                            style={{
                                width: '100%',
                                textAlign: 'left',
                            }}
                        >
                            <nve-card-header>
                                <span nve-text="label emphasis">Example</span>
                            </nve-card-header>
                            <nve-card-content>
                                <pre
                                    nve-text="body sm"
                                    style={{
                                        margin: 0,
                                        padding: 'var(--nve-ref-space-md)',
                                        background:
                                            'var(--nve-sys-layer-floating-background)',
                                        borderRadius:
                                            'var(--nve-ref-border-radius-sm)',
                                        overflowX: 'auto',
                                        fontFamily: 'monospace',
                                    }}
                                >
                                    <code>
                                        screentest.validator(
                                        validation_workflow=validate_nodes_workflow,
                                        on_node_pass=pass_handler, # Optional
                                        on_node_fail=fail_handler # Optional )
                                    </code>
                                </pre>
                            </nve-card-content>
                        </nve-card>
                    </div>
                </main>
            </ScreenFormShell>
        )
    }

    const scriptIdTrimmed = (scriptId ?? '').trim()
    const scriptIdLookupEntrypoints = scriptIdLookupResult?.entrypoints ?? []
    const scriptIdSectionMessage =
        validationWorkflowMode === VALIDATION_WORKFLOW_MODES.EXPLICIT_SCRIPT_ID
            ? hasSearchedEntrypointsByScriptId &&
              !isLoadingEntrypointsByScriptId &&
              scriptIdLookupEntrypoints.length === 0
                ? 'No entrypoints found for the given script ID'
                : validationErrors.entrypoint
                  ? scriptIdTrimmed === ''
                      ? 'Please enter a Script ID to load available entrypoints'
                      : 'Please select an entrypoint'
                  : null
            : null
    return (
        <ScreenFormShell>
            <ScreenFormBreadcrumb />

            <header
                style={{
                    flexShrink: 0,
                    borderBottom: '1px solid var(--nve-ref-border-color)',
                }}
            >
                <div
                    nve-layout="row gap:md align:vertical-center pad:md"
                    style={{
                        justifyContent: 'space-between',
                        flexWrap: 'wrap',
                    }}
                >
                    <div nve-layout="column gap:xxs">
                        <h1 nve-text="heading sm semibold">
                            Start Screen Test Workflow
                        </h1>
                        <p nve-text="body sm muted">
                            Configure test nodes and grouping phases
                        </p>
                    </div>
                    {temporalUIBasePath && (
                        <nve-button
                            type="button"
                            container="flat"
                            size="sm"
                            onClick={() => {
                                window.location.href = temporalUIBasePath
                            }}
                        >
                            View Workflows
                        </nve-button>
                    )}
                </div>
            </header>

            <main
                style={{
                    flex: '1 1 auto',
                    overflowY: 'auto',
                }}
            >
                <form
                    onSubmit={handleSubmit}
                    noValidate
                    nve-layout="column gap:lg pad:md"
                >
                    {error && (
                        <div ref={errorMessageRef}>
                            <nve-alert status="danger">
                                <span nve-text="body sm">{error}</span>
                            </nve-alert>
                        </div>
                    )}

                    {/* Validation Workflow Selection */}
                    <ScriptVersionPicker
                        scriptId={scriptId}
                        selectedEntrypoint={selectedEntrypoint}
                        validationErrors={validationErrors}
                        validationWorkflowMode={validationWorkflowMode}
                        scriptIdLookupResult={scriptIdLookupResult}
                        scriptIdSearchDebounceRef={scriptIdSearchDebounceRef}
                        hasSearchedEntrypointsByScriptId={
                            hasSearchedEntrypointsByScriptId
                        }
                        isLoadingEntrypointsByScriptId={
                            isLoadingEntrypointsByScriptId
                        }
                        scriptIdLookupEntrypoints={scriptIdLookupEntrypoints}
                        scriptIdSectionMessage={scriptIdSectionMessage}
                        availableEntrypoints={availableEntrypoints}
                        handleEntrypointChange={handleEntrypointChange}
                        setScriptId={setScriptId}
                        setEntrypointName={setEntrypointName}
                        setSelectedEntrypoint={setSelectedEntrypoint}
                        setHasSearchedScriptInfoByScriptId={
                            setHasSearchedScriptInfoByScriptId
                        }
                        fetchScriptInfoByScriptId={fetchScriptInfoByScriptId}
                        setValidationErrors={setValidationErrors}
                        clearScriptIdSectionState={clearScriptIdSectionState}
                        setValidationWorkflowMode={setValidationWorkflowMode}
                        validationWorkflowSectionRef={
                            validationWorkflowSectionRef
                        }
                    />

                    {/* Node Selection - New Section */}
                    <nve-card
                        ref={nodeSelectionSectionRef}
                        style={{
                            width: '100%',
                            ...cardErrorOutlineStyle(
                                validationErrors.nodeSelection
                            ),
                        }}
                    >
                        <nve-card-header>
                            <div
                                nve-layout="row gap:md align:vertical-center"
                                style={{
                                    width: '100%',
                                    justifyContent: 'space-between',
                                    flexWrap: 'wrap',
                                }}
                            >
                                <div nve-layout="row gap:sm align:vertical-center">
                                    <nve-icon
                                        name="columns"
                                        size="sm"
                                        style={{
                                            color: 'var(--nve-sys-text-muted-color)',
                                        }}
                                    />
                                    <h2 nve-text="heading medium">
                                        Node Selection <RequiredFieldMark />
                                    </h2>
                                </div>
                                <nve-button
                                    type="button"
                                    size="sm"
                                    container="flat"
                                    pressed={showNodePreview}
                                    onClick={() => {
                                        return setShowNodePreview(
                                            !showNodePreview
                                        )
                                    }}
                                >
                                    {showNodePreview
                                        ? 'Hide Preview'
                                        : 'Show Preview'}
                                </nve-button>
                            </div>
                        </nve-card-header>
                        <nve-card-content nve-layout="column gap:md">
                            {/* Node selection mode tabs */}
                            <nve-tabs
                                behavior-select
                                style={{
                                    borderBottom:
                                        '1px solid var(--nve-ref-border-color)',
                                }}
                            >
                                {slurmAvailable && (
                                    <nve-tabs-item
                                        selected={
                                            nodeSelectionMode ===
                                            NODE_SELECTION_MODES.SLURM
                                        }
                                        onClick={() => {
                                            if (
                                                nodeSelectionMode ===
                                                NODE_SELECTION_MODES.SLURM
                                            ) {
                                                return
                                            }
                                            setNodeSelectionMode(
                                                NODE_SELECTION_MODES.SLURM
                                            )
                                            setRawExplicitNodes('')
                                            setNodeSelection((prev) => {
                                                return {
                                                    ...prev,
                                                    explicit_nodes: [],
                                                    categories: [],
                                                }
                                            })
                                        }}
                                    >
                                        SLURM Query
                                    </nve-tabs-item>
                                )}
                                <nve-tabs-item
                                    selected={
                                        nodeSelectionMode ===
                                        NODE_SELECTION_MODES.EXPLICIT
                                    }
                                    onClick={() => {
                                        if (
                                            nodeSelectionMode ===
                                            NODE_SELECTION_MODES.EXPLICIT
                                        ) {
                                            return
                                        }
                                        setNodeSelectionMode(
                                            NODE_SELECTION_MODES.EXPLICIT
                                        )
                                        setRawSlurmReservation('')
                                        setRawTargetGroups('')
                                        setNodeSelection((prev) => {
                                            return {
                                                ...prev,
                                                slurm_reservation: '',
                                                node_states: [],
                                                hostname_regex: '',
                                                regex_group_index: 1,
                                                target_groups: [],
                                                categories: [],
                                            }
                                        })
                                    }}
                                >
                                    Explicit Nodes
                                </nve-tabs-item>
                                {/* nve-tabs-item auto-hides when its combobox has no items,
                                    so this tab disappears naturally when all categories are blocked */}
                                {categorySelectionEnabled && (
                                    <nve-tabs-item
                                        selected={
                                            nodeSelectionMode ===
                                            NODE_SELECTION_MODES.CATEGORY
                                        }
                                        onClick={() => {
                                            if (
                                                nodeSelectionMode ===
                                                NODE_SELECTION_MODES.CATEGORY
                                            ) {
                                                return
                                            }
                                            setNodeSelectionMode(
                                                NODE_SELECTION_MODES.CATEGORY
                                            )
                                            setRawSlurmReservation('')
                                            setRawExplicitNodes('')
                                            setRawTargetGroups('')
                                            setNodeSelection((prev) => {
                                                return {
                                                    ...prev,
                                                    slurm_reservation: '',
                                                    node_states: [],
                                                    explicit_nodes: [],
                                                    hostname_regex: '',
                                                    regex_group_index: 1,
                                                    target_groups: [],
                                                }
                                            })
                                        }}
                                    >
                                        Category
                                    </nve-tabs-item>
                                )}
                            </nve-tabs>

                            {/* SLURM Query mode */}
                            {slurmAvailable &&
                                nodeSelectionMode ===
                                    NODE_SELECTION_MODES.SLURM && (
                                    <div nve-layout="column gap:sm">
                                        <nve-select style={{ width: '100%' }}>
                                            <label>SLURM Reservation</label>
                                            <select
                                                value={rawSlurmReservation}
                                                onChange={(e) => {
                                                    const newValue =
                                                        e.target.value
                                                    setRawSlurmReservation(
                                                        newValue
                                                    )
                                                    updateNodeSelection(
                                                        'slurm_reservation',
                                                        newValue
                                                    )
                                                    if (
                                                        validationErrors.nodeSelection &&
                                                        newValue
                                                    ) {
                                                        setValidationErrors(
                                                            (prev) => ({
                                                                ...prev,
                                                                nodeSelection: false,
                                                            })
                                                        )
                                                    }
                                                }}
                                            >
                                                <option value="">
                                                    Select a reservation
                                                </option>
                                                {(rawSlurmReservation &&
                                                !availableReservations.includes(
                                                    rawSlurmReservation
                                                )
                                                    ? [
                                                          rawSlurmReservation,
                                                          ...availableReservations,
                                                      ]
                                                    : availableReservations
                                                ).map((reservation) => {
                                                    return (
                                                        <option
                                                            key={reservation}
                                                            value={reservation}
                                                        >
                                                            {reservation}
                                                        </option>
                                                    )
                                                })}
                                            </select>
                                            <nve-control-message>
                                                Filter nodes by SLURM
                                                reservation
                                            </nve-control-message>
                                        </nve-select>
                                        <HostnameRegexFilter
                                            nodeSelection={nodeSelection}
                                            updateNodeSelection={
                                                updateNodeSelection
                                            }
                                            rawTargetGroups={rawTargetGroups}
                                            setRawTargetGroups={
                                                setRawTargetGroups
                                            }
                                        />
                                    </div>
                                )}

                            {/* Explicit Nodes mode */}
                            {nodeSelectionMode ===
                                NODE_SELECTION_MODES.EXPLICIT && (
                                <nve-textarea style={{ width: '100%' }}>
                                    <label>Node Names</label>
                                    <textarea
                                        value={rawExplicitNodes}
                                        onChange={(e) => {
                                            const raw = e.target.value
                                            const nodes = raw
                                                .split('\n')
                                                .map((s) => {
                                                    return s.trim()
                                                })
                                                .filter((s) => {
                                                    return s
                                                })
                                            setRawExplicitNodes(raw)
                                            updateNodeSelection(
                                                'explicit_nodes',
                                                nodes
                                            )
                                            if (
                                                validationErrors.nodeSelection &&
                                                nodes.length > 0
                                            ) {
                                                setValidationErrors((prev) => ({
                                                    ...prev,
                                                    nodeSelection: false,
                                                }))
                                            }
                                        }}
                                        placeholder="node001&#10;node002&#10;node003"
                                        rows={6}
                                        style={{
                                            fontFamily: 'monospace',
                                            fontSize:
                                                'var(--nve-ref-font-size-sm)',
                                        }}
                                    />
                                    <nve-control-message>
                                        One node name per line
                                    </nve-control-message>
                                </nve-textarea>
                            )}

                            {/* Category mode */}
                            {categorySelectionEnabled &&
                                nodeSelectionMode ===
                                    NODE_SELECTION_MODES.CATEGORY && (
                                    <div nve-layout="column gap:md">
                                        {availableCategories.length === 0 ? (
                                            <nve-alert status="warning">
                                                All categories are blocked for
                                                this environment. Contact
                                                support to get categories
                                                allowlisted.
                                            </nve-alert>
                                        ) : (
                                            <>
                                                <nve-combobox
                                                    style={{
                                                        width: '100%',
                                                        '--scroll-height':
                                                            '220px',
                                                    }}
                                                >
                                                    <label>
                                                        Categories{' '}
                                                        <RequiredFieldMark />
                                                    </label>
                                                    <input
                                                        type="search"
                                                        placeholder="Select categories…"
                                                    />
                                                    <select
                                                        multiple
                                                        value={
                                                            nodeSelection.categories
                                                        }
                                                        onChange={(e) => {
                                                            const selected =
                                                                Array.from(
                                                                    e.target
                                                                        .selectedOptions
                                                                ).map((o) => {
                                                                    return o.value
                                                                })
                                                            setNodeSelection(
                                                                (prev) => {
                                                                    return {
                                                                        ...prev,
                                                                        categories:
                                                                            selected,
                                                                    }
                                                                }
                                                            )
                                                            if (
                                                                validationErrors.nodeSelection &&
                                                                selected.length >
                                                                    0
                                                            ) {
                                                                setValidationErrors(
                                                                    (prev) => ({
                                                                        ...prev,
                                                                        nodeSelection: false,
                                                                    })
                                                                )
                                                            }
                                                        }}
                                                    >
                                                        {availableCategories.map(
                                                            (cat) => {
                                                                return (
                                                                    <option
                                                                        key={
                                                                            cat
                                                                        }
                                                                        value={
                                                                            cat
                                                                        }
                                                                    >
                                                                        {cat}
                                                                    </option>
                                                                )
                                                            }
                                                        )}
                                                    </select>
                                                    <nve-control-message>
                                                        Select one or more
                                                        categories. Nodes
                                                        matching any selected
                                                        category will be
                                                        included.
                                                    </nve-control-message>
                                                </nve-combobox>
                                                <HostnameRegexFilter
                                                    nodeSelection={
                                                        nodeSelection
                                                    }
                                                    updateNodeSelection={
                                                        updateNodeSelection
                                                    }
                                                    rawTargetGroups={
                                                        rawTargetGroups
                                                    }
                                                    setRawTargetGroups={
                                                        setRawTargetGroups
                                                    }
                                                />
                                            </>
                                        )}
                                    </div>
                                )}

                            {validationErrors.nodeSelection && (
                                <nve-alert status="danger">
                                    <div
                                        nve-layout="column gap:sm"
                                        style={{
                                            color: 'var(--color)',
                                            fontSize:
                                                'var(--nve-ref-font-size-sm)',
                                            lineHeight: 1.5,
                                        }}
                                    >
                                        <p
                                            style={{
                                                margin: 0,
                                            }}
                                        >
                                            Please provide 1 of the following:
                                        </p>
                                        <ul
                                            style={{
                                                margin: 0,
                                                paddingLeft: '1.5rem',
                                                listStyleType: 'disc',
                                                listStylePosition: 'outside',
                                            }}
                                        >
                                            <li
                                                style={{
                                                    marginBottom:
                                                        'var(--nve-ref-space-xxs)',
                                                }}
                                            >
                                                A SLURM reservation (with an
                                                optional Hostname Filter)
                                            </li>
                                            <li>
                                                Explicit node names (one per
                                                line)
                                            </li>
                                            {categorySelectionEnabled && (
                                                <li>One or more categories</li>
                                            )}
                                        </ul>
                                    </div>
                                </nve-alert>
                            )}

                            {/* Node Preview */}
                            <NodePreviewPanel
                                nodeSelection={nodeSelection}
                                nodeSelectionMode={nodeSelectionMode}
                                visible={showNodePreview}
                            />
                        </nve-card-content>
                    </nve-card>

                    {selectedEntrypoint && (
                        <>
                            {availableEntrypoints.find((ep) => {
                                return ep.Script === selectedEntrypoint
                            })?.LaunchArgsConfig?.length > 0 && (
                                <nve-card style={{ width: '100%' }}>
                                    <nve-card-header>
                                        <div nve-layout="row gap:sm align:vertical-center">
                                            <nve-icon
                                                name="tag"
                                                size="sm"
                                                style={{
                                                    color: 'var(--nve-sys-text-muted-color)',
                                                }}
                                            />
                                            <h2 nve-text="heading sm semibold">
                                                Launch Arguments
                                            </h2>
                                        </div>
                                    </nve-card-header>
                                    <nve-card-content>
                                        {(() => {
                                            const argDefs = (
                                                availableEntrypoints.find(
                                                    (ep) => {
                                                        return (
                                                            ep.Script ===
                                                            selectedEntrypoint
                                                        )
                                                    }
                                                )?.LaunchArgsConfig ?? []
                                            )
                                                .slice()
                                                .sort((a, b) => {
                                                    // ordered args first (lower `order` hint wins);
                                                    // unordered args self-organize alphabetically after
                                                    const ao =
                                                        a.order == null ||
                                                        a.order < 0
                                                            ? Infinity
                                                            : a.order
                                                    const bo =
                                                        b.order == null ||
                                                        b.order < 0
                                                            ? Infinity
                                                            : b.order
                                                    if (ao !== bo) {
                                                        return ao - bo
                                                    }
                                                    return a.name.localeCompare(
                                                        b.name
                                                    )
                                                })

                                            const parseCsv = function parseCsv(
                                                value
                                            ) {
                                                return String(value ?? '')
                                                    .split(',')
                                                    .map((t) => t.trim())
                                                    .filter(Boolean)
                                            }

                                            const renderLaunchArg =
                                                function renderLaunchArg(
                                                    launchArg
                                                ) {
                                                    const message =
                                                        buildLaunchArgMessage(
                                                            launchArg.description,
                                                            launchArg.default
                                                        )
                                                    const currentValue =
                                                        predefinedLaunchArgs[
                                                            launchArg.name
                                                        ]
                                                    const isAtDefault =
                                                        launchArg.default ==
                                                            null ||
                                                        String(
                                                            currentValue ??
                                                                launchArg.default
                                                        ) ===
                                                            String(
                                                                launchArg.default
                                                            )
                                                    const controlMessage =
                                                        message != null ? (
                                                            <nve-control-message>
                                                                {launchArg.default !=
                                                                    null && (
                                                                    <nve-icon
                                                                        slot="icon"
                                                                        name={
                                                                            isAtDefault
                                                                                ? 'doc-checkmark'
                                                                                : 'fork'
                                                                        }
                                                                        style={
                                                                            isAtDefault
                                                                                ? undefined
                                                                                : {
                                                                                      '--color':
                                                                                          'var(--nve-ref-color-brand-green-800)',
                                                                                  }
                                                                        }
                                                                    />
                                                                )}
                                                                {message}
                                                            </nve-control-message>
                                                        ) : null

                                                    if (
                                                        launchArg.type ===
                                                        'boolean'
                                                    ) {
                                                        return (
                                                            <div
                                                                key={
                                                                    launchArg.name
                                                                }
                                                                nve-layout="column gap:xs"
                                                            >
                                                                <nve-checkbox>
                                                                    <label nve-text="body sm">
                                                                        {formatArgLabel(
                                                                            launchArg.name
                                                                        )}
                                                                    </label>
                                                                    <input
                                                                        type="checkbox"
                                                                        checked={Boolean(
                                                                            currentValue ??
                                                                            launchArg.default ??
                                                                            false
                                                                        )}
                                                                        onChange={(
                                                                            e
                                                                        ) => {
                                                                            return updatePredefinedLaunchArg(
                                                                                launchArg.name,
                                                                                e
                                                                                    .target
                                                                                    .checked,
                                                                                launchArg.type
                                                                            )
                                                                        }}
                                                                    />
                                                                </nve-checkbox>
                                                                {controlMessage}
                                                            </div>
                                                        )
                                                    }

                                                    const hasChoices =
                                                        Array.isArray(
                                                            launchArg.choices
                                                        ) &&
                                                        launchArg.choices
                                                            .length > 0

                                                    if (
                                                        hasChoices &&
                                                        launchArg.multi
                                                    ) {
                                                        // multi-select over choices; the VALUE stays a comma-separated
                                                        // string (declared choice order preserved in the join)
                                                        const selected =
                                                            new Set(
                                                                parseCsv(
                                                                    currentValue ??
                                                                        launchArg.default
                                                                )
                                                            )
                                                        return (
                                                            <div
                                                                key={
                                                                    launchArg.name
                                                                }
                                                                nve-layout="column gap:xs"
                                                            >
                                                                <label
                                                                    nve-text="body sm"
                                                                    style={{
                                                                        // this standalone (non-slotted) label misses the
                                                                        // design-system styling other widgets' slotted
                                                                        // arg-name labels get; match their medium weight
                                                                        // and capitalize so only the choice VALUES render
                                                                        // verbatim, not the arg name.
                                                                        fontWeight:
                                                                            'var(--nve-ref-font-weight-medium)',
                                                                        textTransform:
                                                                            'capitalize',
                                                                    }}
                                                                >
                                                                    {formatArgLabel(
                                                                        launchArg.name
                                                                    )}
                                                                </label>
                                                                <div nve-layout="column gap:2xs">
                                                                    {launchArg.choices.map(
                                                                        (
                                                                            choice
                                                                        ) => {
                                                                            return (
                                                                                <nve-checkbox
                                                                                    key={
                                                                                        choice
                                                                                    }
                                                                                >
                                                                                    <label
                                                                                        nve-text="body sm"
                                                                                        style={{
                                                                                            // choices are literal VALUES — show
                                                                                            // them verbatim. The NVE control
                                                                                            // shadow rule is
                                                                                            //   ::slotted(label){text-transform:
                                                                                            //   var(--label-text-transform)!important}
                                                                                            // (default capitalize), so inline
                                                                                            // text-transform can't win — override
                                                                                            // the var it reads instead.
                                                                                            '--label-text-transform':
                                                                                                'none',
                                                                                        }}
                                                                                    >
                                                                                        {
                                                                                            choice
                                                                                        }
                                                                                    </label>
                                                                                    <input
                                                                                        type="checkbox"
                                                                                        checked={selected.has(
                                                                                            choice
                                                                                        )}
                                                                                        onChange={(
                                                                                            e
                                                                                        ) => {
                                                                                            const next =
                                                                                                new Set(
                                                                                                    selected
                                                                                                )
                                                                                            if (
                                                                                                e
                                                                                                    .target
                                                                                                    .checked
                                                                                            ) {
                                                                                                next.add(
                                                                                                    choice
                                                                                                )
                                                                                            } else {
                                                                                                next.delete(
                                                                                                    choice
                                                                                                )
                                                                                            }
                                                                                            return updatePredefinedLaunchArg(
                                                                                                launchArg.name,
                                                                                                launchArg.choices
                                                                                                    .filter(
                                                                                                        (
                                                                                                            c
                                                                                                        ) => {
                                                                                                            return next.has(
                                                                                                                c
                                                                                                            )
                                                                                                        }
                                                                                                    )
                                                                                                    .join(
                                                                                                        ','
                                                                                                    ),
                                                                                                launchArg.type
                                                                                            )
                                                                                        }}
                                                                                    />
                                                                                </nve-checkbox>
                                                                            )
                                                                        }
                                                                    )}
                                                                </div>
                                                                {controlMessage}
                                                            </div>
                                                        )
                                                    }

                                                    if (hasChoices) {
                                                        return (
                                                            <nve-select
                                                                key={
                                                                    launchArg.name
                                                                }
                                                                layout="vertical-inline"
                                                                style={{
                                                                    width: '100%',
                                                                }}
                                                            >
                                                                <label>
                                                                    {formatArgLabel(
                                                                        launchArg.name
                                                                    )}
                                                                </label>
                                                                <select
                                                                    value={String(
                                                                        currentValue ??
                                                                            launchArg.default ??
                                                                            ''
                                                                    )}
                                                                    onChange={(
                                                                        e
                                                                    ) => {
                                                                        return updatePredefinedLaunchArg(
                                                                            launchArg.name,
                                                                            e
                                                                                .target
                                                                                .value,
                                                                            launchArg.type
                                                                        )
                                                                    }}
                                                                >
                                                                    {!launchArg.choices.includes(
                                                                        String(
                                                                            launchArg.default ??
                                                                                ''
                                                                        )
                                                                    ) && (
                                                                        <option value="">
                                                                            (unset)
                                                                        </option>
                                                                    )}
                                                                    {launchArg.choices.map(
                                                                        (
                                                                            choice
                                                                        ) => {
                                                                            return (
                                                                                <option
                                                                                    key={
                                                                                        choice
                                                                                    }
                                                                                    value={
                                                                                        choice
                                                                                    }
                                                                                >
                                                                                    {
                                                                                        choice
                                                                                    }
                                                                                </option>
                                                                            )
                                                                        }
                                                                    )}
                                                                </select>
                                                                {controlMessage}
                                                            </nve-select>
                                                        )
                                                    }

                                                    const isLongDefault =
                                                        launchArg.type ===
                                                            'string' &&
                                                        typeof launchArg.default ===
                                                            'string' &&
                                                        launchArg.default
                                                            .length >
                                                            LAUNCH_ARG_TEXTAREA_CHAR_THRESHOLD

                                                    if (
                                                        launchArg.multiline ===
                                                            true ||
                                                        isLongDefault
                                                    ) {
                                                        return (
                                                            <nve-textarea
                                                                key={
                                                                    launchArg.name
                                                                }
                                                                layout="vertical-inline"
                                                                style={{
                                                                    width: '100%',
                                                                }}
                                                            >
                                                                <label>
                                                                    {formatArgLabel(
                                                                        launchArg.name
                                                                    )}
                                                                </label>
                                                                <textarea
                                                                    style={
                                                                        launchArg.multiline ===
                                                                        true
                                                                            ? {
                                                                                  fontFamily:
                                                                                      'monospace',
                                                                                  minHeight:
                                                                                      '14em',
                                                                              }
                                                                            : undefined
                                                                    }
                                                                    placeholder={
                                                                        launchArg.placeholder ||
                                                                        undefined
                                                                    }
                                                                    value={
                                                                        currentValue ??
                                                                        ''
                                                                    }
                                                                    onChange={(
                                                                        e
                                                                    ) => {
                                                                        return updatePredefinedLaunchArg(
                                                                            launchArg.name,
                                                                            e
                                                                                .target
                                                                                .value,
                                                                            launchArg.type
                                                                        )
                                                                    }}
                                                                />
                                                                {controlMessage}
                                                            </nve-textarea>
                                                        )
                                                    }

                                                    return (
                                                        <nve-input
                                                            key={launchArg.name}
                                                            layout="vertical-inline"
                                                            style={{
                                                                width: '100%',
                                                            }}
                                                        >
                                                            <label>
                                                                {formatArgLabel(
                                                                    launchArg.name
                                                                )}
                                                            </label>
                                                            <input
                                                                type={
                                                                    launchArg.type ===
                                                                    'number'
                                                                        ? 'number'
                                                                        : 'text'
                                                                }
                                                                placeholder={
                                                                    launchArg.placeholder ||
                                                                    undefined
                                                                }
                                                                value={
                                                                    currentValue ??
                                                                    ''
                                                                }
                                                                onChange={(
                                                                    e
                                                                ) => {
                                                                    return updatePredefinedLaunchArg(
                                                                        launchArg.name,
                                                                        e.target
                                                                            .value,
                                                                        launchArg.type
                                                                    )
                                                                }}
                                                            />
                                                            {controlMessage}
                                                        </nve-input>
                                                    )
                                                }

                                            const gridStyle = {
                                                display: 'grid',
                                                gridTemplateColumns:
                                                    'repeat(auto-fill, minmax(18rem, 1fr))',
                                                gap: '36px 48px',
                                            }

                                            // group sections: a group's position = the minimum `order`
                                            // hint among its args; hint-less groups keep first-appearance
                                            // order (of the sorted list) after ordered ones; ungrouped
                                            // args render last. A config declaring NO groups renders
                                            // exactly as before: one flat grid, no section chrome.
                                            const groupOrder = []
                                            const grouped = new Map()
                                            const groupMinOrder = new Map()
                                            argDefs.forEach((launchArg) => {
                                                const group =
                                                    launchArg.group || ''
                                                if (!grouped.has(group)) {
                                                    groupOrder.push(group)
                                                    grouped.set(group, [])
                                                    groupMinOrder.set(
                                                        group,
                                                        Infinity
                                                    )
                                                }
                                                grouped
                                                    .get(group)
                                                    .push(launchArg)
                                                const order =
                                                    launchArg.order == null ||
                                                    launchArg.order < 0
                                                        ? Infinity
                                                        : launchArg.order
                                                groupMinOrder.set(
                                                    group,
                                                    Math.min(
                                                        groupMinOrder.get(
                                                            group
                                                        ),
                                                        order
                                                    )
                                                )
                                            })
                                            groupOrder.sort((a, b) => {
                                                if (a === '') {
                                                    return 1
                                                }
                                                if (b === '') {
                                                    return -1
                                                }
                                                const ao = groupMinOrder.get(a)
                                                const bo = groupMinOrder.get(b)
                                                if (ao !== bo) {
                                                    return ao - bo
                                                }
                                                return 0 // stable: keep first-appearance order otherwise
                                            })

                                            if (
                                                groupOrder.length === 1 &&
                                                groupOrder[0] === ''
                                            ) {
                                                return (
                                                    <div style={gridStyle}>
                                                        {argDefs.map(
                                                            renderLaunchArg
                                                        )}
                                                    </div>
                                                )
                                            }

                                            return groupOrder.map((group) => {
                                                return (
                                                    <details
                                                        key={group || '(other)'}
                                                        open
                                                        style={{
                                                            marginBottom:
                                                                '16px',
                                                        }}
                                                    >
                                                        <summary
                                                            nve-text="body md semibold"
                                                            style={{
                                                                cursor: 'pointer',
                                                                marginBottom:
                                                                    '12px',
                                                            }}
                                                        >
                                                            {group || 'Other'}{' '}
                                                            <span nve-text="body sm muted">
                                                                (
                                                                {
                                                                    grouped.get(
                                                                        group
                                                                    ).length
                                                                }
                                                                )
                                                            </span>
                                                        </summary>
                                                        <div style={gridStyle}>
                                                            {grouped
                                                                .get(group)
                                                                .map(
                                                                    renderLaunchArg
                                                                )}
                                                        </div>
                                                    </details>
                                                )
                                            })
                                        })()}
                                    </nve-card-content>
                                </nve-card>
                            )}
                        </>
                    )}

                    <nve-card style={{ width: '100%' }}>
                        <nve-card-header>
                            <div
                                nve-layout="row gap:md align:vertical-center"
                                style={{
                                    width: '100%',
                                    justifyContent: 'space-between',
                                }}
                            >
                                <div nve-layout="row gap:sm align:vertical-center">
                                    <nve-icon
                                        name="rectangle-stack-vertical"
                                        size="sm"
                                        style={{
                                            color: 'var(--nve-sys-text-muted-color)',
                                        }}
                                    />
                                    <h2 nve-text="heading sm semibold">
                                        Phases
                                    </h2>
                                </div>
                                <nve-icon-button
                                    type="button"
                                    icon-name="copy"
                                    title="Copy phases configuration"
                                    onClick={handleCopyPhases}
                                />
                            </div>
                        </nve-card-header>
                        <nve-card-content nve-layout="column gap:md">
                            <p nve-text="body sm muted">
                                Define how selected nodes will be grouped for
                                testing. Phases execute in order until all nodes
                                converge.
                            </p>

                            <div
                                nve-layout="column gap:md"
                                onDragLeave={handleDragLeave}
                            >
                                {(phases || []).map((phase, index) => {
                                    return (
                                        <DraggablePhaseItem
                                            key={index}
                                            phase={phase}
                                            index={index}
                                            onDragStart={handleDragStart}
                                            onDragOver={handleDragOver}
                                            onDrop={handleDrop}
                                            onEdit={handleEditPhase}
                                            onDelete={handleDeletePhase}
                                            isDraggedOver={
                                                draggedOverIndex === index
                                            }
                                        />
                                    )
                                })}
                            </div>

                            <nve-button
                                type="button"
                                container="flat"
                                style={{
                                    width: '100%',
                                    borderStyle: 'dashed',
                                    borderWidth: '2px',
                                    borderColor:
                                        'var(--nve-ref-border-color-muted)',
                                }}
                                onClick={handleAddPhase}
                            >
                                <span
                                    nve-layout="row gap:sm align:vertical-center"
                                    style={{
                                        width: '100%',
                                        justifyContent: 'center',
                                    }}
                                >
                                    <nve-icon
                                        name="plus-circle"
                                        size="sm"
                                        style={{
                                            color: 'var(--nve-sys-text-muted-color)',
                                        }}
                                    />
                                    <span nve-text="body sm">
                                        Add Grouping Phase
                                    </span>
                                </span>
                            </nve-button>
                        </nve-card-content>
                    </nve-card>

                    <nve-card style={{ width: '100%' }}>
                        <nve-card-header>
                            <div nve-layout="row gap:sm align:vertical-center">
                                <nve-icon
                                    name="gear"
                                    size="sm"
                                    style={{
                                        color: 'var(--nve-sys-text-muted-color)',
                                    }}
                                />
                                <h2 nve-text="heading sm semibold">
                                    Advanced Settings
                                </h2>
                            </div>
                        </nve-card-header>
                        <nve-card-content nve-layout="column gap:lg">
                            <nve-input style={{ width: '100%' }}>
                                <label>Maximum Parallel Tests</label>
                                <input
                                    type="number"
                                    min="1"
                                    max="500"
                                    value={maxParallelTests}
                                    onChange={(e) => {
                                        return setMaxParallelTests(
                                            e.target.value === ''
                                                ? ''
                                                : parseInt(e.target.value) || ''
                                        )
                                    }}
                                    onBlur={(e) => {
                                        const value = parseInt(e.target.value)
                                        if (isNaN(value) || value < 1) {
                                            setMaxParallelTests(
                                                defaultMaxParallel
                                            )
                                        } else if (value > maxParallelCap) {
                                            setMaxParallelTests(maxParallelCap)
                                        } else {
                                            setMaxParallelTests(value)
                                        }
                                    }}
                                />
                                <nve-control-message>
                                    Number of validation workflows to run
                                    concurrently
                                </nve-control-message>
                            </nve-input>

                            <nve-input style={{ width: '100%' }}>
                                <label>Custom Workflow ID Prefix</label>
                                <input
                                    type="text"
                                    value={customWorkflowIDPrefix}
                                    onChange={(e) => {
                                        return setCustomWorkflowIDPrefix(
                                            e.target.value.replace(
                                                /[^a-zA-Z0-9_-]/g,
                                                ''
                                            )
                                        )
                                    }}
                                    placeholder="e.g., maintenance-rack72"
                                />
                                <nve-control-message>
                                    Optional prefix for the workflow ID to help
                                    identify this test run (this will replace
                                    the script name in the workflow ID)
                                </nve-control-message>
                            </nve-input>

                            <nve-divider />

                            <nve-checkbox>
                                <label>Enable Sieve Mode</label>
                                <input
                                    type="checkbox"
                                    checked={sieveEnabled}
                                    onChange={(e) => {
                                        return setSieveEnabled(e.target.checked)
                                    }}
                                />
                                <nve-control-message>
                                    Automatically retry failed nodes in
                                    progressively smaller groups
                                </nve-control-message>
                            </nve-checkbox>

                            {sieveEnabled && (
                                <div
                                    nve-layout="column gap:lg"
                                    style={{
                                        paddingLeft: 'var(--nve-ref-space-lg)',
                                    }}
                                >
                                    <nve-input style={{ width: '100%' }}>
                                        <label>Minimum Group Size</label>
                                        <input
                                            type="number"
                                            min="1"
                                            value={minGroupSize}
                                            onChange={(e) => {
                                                return setMinGroupSize(
                                                    e.target.value === ''
                                                        ? ''
                                                        : parseInt(
                                                              e.target.value
                                                          ) || ''
                                                )
                                            }}
                                            onBlur={(e) => {
                                                const value = parseInt(
                                                    e.target.value
                                                )
                                                if (isNaN(value) || value < 1) {
                                                    setMinGroupSize(1)
                                                } else {
                                                    setMinGroupSize(value)
                                                }
                                            }}
                                        />
                                        <nve-control-message>
                                            Minimum nodes per test group during
                                            sieving
                                        </nve-control-message>
                                    </nve-input>
                                    <nve-input style={{ width: '100%' }}>
                                        <label>Max Node Attempts</label>
                                        <input
                                            type="number"
                                            min="1"
                                            max="20"
                                            value={maxNodeAttempts}
                                            onChange={(e) => {
                                                return setMaxNodeAttempts(
                                                    e.target.value === ''
                                                        ? ''
                                                        : parseInt(
                                                              e.target.value
                                                          ) || ''
                                                )
                                            }}
                                            onBlur={(e) => {
                                                const value = parseInt(
                                                    e.target.value
                                                )
                                                if (isNaN(value) || value < 1) {
                                                    setMaxNodeAttempts(5)
                                                } else {
                                                    setMaxNodeAttempts(value)
                                                }
                                            }}
                                        />
                                        <nve-control-message>
                                            Maximum times a node can fail before
                                            being permanently excluded
                                        </nve-control-message>
                                    </nve-input>
                                </div>
                            )}
                        </nve-card-content>
                    </nve-card>

                    {/* Tags: wrapper needs width 100% (column flex uses align-items:flex-start; otherwise this flex item shrink-wraps) */}
                    <div
                        ref={tagsSectionRef}
                        style={{ width: '100%', minWidth: 0 }}
                    >
                        <TagsInput
                            tags={tags}
                            setTags={(newTags) => {
                                // Clear validation error when user adds tags
                                if (
                                    validationErrors.tags &&
                                    newTags.length > 0
                                ) {
                                    setValidationErrors((prev) => ({
                                        ...prev,
                                        tags: false,
                                    }))
                                }
                                setTags(newTags)
                            }}
                            required={true}
                            error={validationErrors.tags}
                            maxTags={maxTagsPerRun}
                        />
                    </div>

                    <div
                        nve-layout="row gap:md"
                        style={{ justifyContent: 'flex-end' }}
                    >
                        <nve-button
                            type="button"
                            container="flat"
                            onClick={() => {
                                window.location.href =
                                    withTenant('/screen-test')
                            }}
                        >
                            Cancel
                        </nve-button>
                        <nve-button
                            type="submit"
                            interaction="emphasis"
                            disabled={isSubmitting || showPhaseEditor}
                        >
                            {isSubmitting ? (
                                <span
                                    style={{
                                        display: 'inline-flex',
                                        alignItems: 'center',
                                        gap: 'var(--nve-ref-space-sm)',
                                    }}
                                >
                                    <nve-progress-ring
                                        size="xs"
                                        status="accent"
                                    />
                                    Starting...
                                </span>
                            ) : (
                                <span
                                    style={{
                                        display: 'inline-flex',
                                        alignItems: 'center',
                                        gap: 'var(--nve-ref-space-sm)',
                                    }}
                                >
                                    <nve-icon name="lightning-bolt" />
                                    Start Screen Test
                                </span>
                            )}
                        </nve-button>
                    </div>
                </form>
            </main>

            <PhaseEditorModal
                isOpen={showPhaseEditor}
                phase={editingPhase}
                phaseIndex={editingPhaseIndex}
                onSave={handleSavePhase}
                onClose={() => {
                    return setShowPhaseEditor(false)
                }}
            />

            {/* Confirmation Modal */}
            {confirmationPayload && (
                <ConfirmationModal
                    payload={confirmationPayload}
                    onConfirm={handleConfirmedSubmit}
                    onCancel={() => {
                        return setConfirmationPayload(null)
                    }}
                />
            )}
        </ScreenFormShell>
    )
}

// Mount the application
const rootElement = document.getElementById('screen-test-form-root')
if (rootElement) {
    const root = createRoot(rootElement)
    root.render(<ScreenTestFormApp />)
} else {
    console.error("Root element '#screen-test-form-root' not found.")
}
