// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { CSSProperties, ReactNode } from 'react'
import { DEFAULT_CHART_HEIGHT } from './chart-config'

export type ChartCardState =
    | { status: 'loading' }
    | { status: 'data' }
    | { status: 'no-data' }
    | { status: 'error'; message?: string; onRetry?: () => void }

export type ChartCardProps = {
    title: string
    subtitle?: string
    height?: number
    // When true the nve-card stretches to fill its parent (height: 100%).
    // Use when the card lives inside a flex-stretch row so both cards match height.
    fillHeight?: boolean
    state: ChartCardState
    headerContent?: ReactNode
    testId?: string
    children: ReactNode
    legend?: ReactNode
}

const overlayBaseStyle: CSSProperties = {
    position: 'absolute',
    inset: '0',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: 'var(--nve-sys-layer-container-background)',
    zIndex: 10,
}

/**
 * React wrapper around nve-card with overlay states (loading / no-data /
 * error). Children stay mounted across state changes so layout height is
 * preserved — overlays only toggle visibility. The retry button is rendered
 * only when the error state carries an onRetry handler.
 */
export function ChartCard({
    title,
    subtitle,
    height,
    fillHeight,
    state,
    headerContent,
    testId,
    children,
    legend,
}: ChartCardProps) {
    const resolvedHeight = height ?? DEFAULT_CHART_HEIGHT

    return (
        <nve-card
            data-testid={testId}
            style={fillHeight ? { height: '100%' } : undefined}
        >
            <nve-card-header>
                <div
                    nve-layout="row gap:xs align:vertical-center"
                    style={{ minHeight: '24px' }}
                >
                    <h2 nve-text="heading medium">{title}</h2>
                    {subtitle ? (
                        <span nve-text="body muted">{subtitle}</span>
                    ) : null}
                    {headerContent}
                </div>
            </nve-card-header>
            <nve-card-content>
                <div
                    style={{
                        height: `${resolvedHeight}px`,
                        display: 'flex',
                        flexDirection: 'column',
                    }}
                >
                    <div
                        style={{
                            flex: '1 1 0',
                            minHeight: 0,
                            position: 'relative',
                        }}
                    >
                        <div
                            style={{
                                width: '100%',
                                height: '100%',
                                visibility:
                                    state.status === 'data'
                                        ? 'visible'
                                        : 'hidden',
                            }}
                        >
                            {children}
                        </div>
                        {state.status === 'loading' ? (
                            <div
                                style={overlayBaseStyle}
                                nve-layout="row gap:xs align:center align:vertical-center"
                            >
                                <nve-progress-ring size="sm" />
                                <span nve-text="label sm muted">
                                    Loading...
                                </span>
                            </div>
                        ) : null}
                        {state.status === 'no-data' ? (
                            <div style={overlayBaseStyle}>
                                <nve-alert status="accent">
                                    No data available
                                </nve-alert>
                            </div>
                        ) : null}
                        {state.status === 'error' ? (
                            <div style={overlayBaseStyle}>
                                <div
                                    nve-layout="column gap:sm align:center"
                                    style={{ maxWidth: '300px' }}
                                >
                                    <nve-alert status="danger">
                                        {state.message || 'Failed to load data'}
                                    </nve-alert>
                                    {state.onRetry ? (
                                        <nve-button
                                            container="flat"
                                            data-testid="chart-card-retry"
                                            onClick={state.onRetry}
                                        >
                                            <nve-icon name="refresh" />
                                            Retry
                                        </nve-button>
                                    ) : null}
                                </div>
                            </div>
                        ) : null}
                    </div>
                    {legend}
                </div>
            </nve-card-content>
        </nve-card>
    )
}
