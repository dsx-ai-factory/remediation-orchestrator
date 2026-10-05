// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { Tooltip as NveTooltipElement } from '@nvidia-elements/core/tooltip'
import { Doughnut } from 'react-chartjs-2'
import {
    Chart as ChartJS,
    ArcElement,
    DoughnutController,
    Tooltip,
    type ChartOptions,
    type TooltipModel,
} from 'chart.js'
import { ChartCard } from './components/charts/ChartCard'
import { useChartTheme } from './components/charts/useChartTheme'
import { useChartTooltip } from './components/charts/chart-tooltip'

ChartJS.register(ArcElement, DoughnutController, Tooltip)

export type WorkflowScriptPoint = {
    script_name: string
    count: number
}

export type WorkflowNamePoint = {
    workflow_name: string
    count: number
}

type ViewMode = 'script' | 'workflow'

const DOUGHNUT_SIZE = 180

type ActiveWorkflowsChartProps = {
    scriptData: WorkflowScriptPoint[]
    workflowData: WorkflowNamePoint[]
    height?: number
}

function normalizeData(
    mode: ViewMode,
    scriptData: WorkflowScriptPoint[],
    workflowData: WorkflowNamePoint[]
): { name: string; count: number }[] {
    if (mode === 'script') {
        return scriptData.map(function toNormalized(d) {
            return {
                name: d.script_name.replace(/\.star$/, ''),
                count: d.count,
            }
        })
    }
    return workflowData.map(function toNormalized(d) {
        return { name: d.workflow_name, count: d.count }
    })
}

// scrollWidth on a flex item with overflow:hidden equals clientWidth in
// Chrome/Safari even when text is visually clipped. Range.getBoundingClientRect
// measures the actual rendered text width and is not affected by flex clipping.
function isTextTruncated(el: HTMLElement): boolean {
    const range = document.createRange()
    range.selectNodeContents(el)
    return (
        range.getBoundingClientRect().width > el.getBoundingClientRect().width
    )
}

function LegendTooltip({
    label,
    clientX,
    clientY,
}: {
    label: string | null
    clientX: number
    clientY: number
}) {
    const anchorId = useId()
    const tooltipRef = useRef<NveTooltipElement | null>(null)
    const isVisible = label !== null

    useEffect(
        function syncPopover() {
            const tooltip = tooltipRef.current
            if (!tooltip) return
            if (tooltip.getAttribute('popover') !== 'manual') {
                tooltip.setAttribute('popover', 'manual')
            }
            if (isVisible) {
                if (!tooltip.matches(':popover-open')) tooltip.showPopover()
            } else {
                if (tooltip.matches(':popover-open')) tooltip.hidePopover()
            }
        },
        [isVisible]
    )

    return createPortal(
        <>
            <div
                id={anchorId}
                style={{
                    position: 'fixed',
                    left: clientX,
                    top: clientY - 24,
                    width: 1,
                    height: 1,
                    opacity: 0,
                    pointerEvents: 'none',
                }}
            />
            <nve-tooltip
                ref={tooltipRef}
                anchor={anchorId}
                position="top"
                alignment="center"
                style={{
                    pointerEvents: 'none',
                    '--background': '#fefce8',
                    '--color': '#1a1a1a',
                }}
            >
                {label ?? ''}
            </nve-tooltip>
        </>,
        document.body
    )
}

export function ActiveWorkflowsChart({
    scriptData,
    workflowData,
    height,
}: ActiveWorkflowsChartProps) {
    const [mode, setMode] = useState<ViewMode>('script')
    const [legendTooltip, setLegendTooltip] = useState<{
        name: string
        x: number
        y: number
    } | null>(null)
    const hideTooltipTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
    const theme = useChartTheme()

    const items = useMemo(
        function computeItems() {
            return normalizeData(mode, scriptData, workflowData)
        },
        [mode, scriptData, workflowData]
    )

    const total = items.reduce(function sumCounts(acc, d) {
        return acc + d.count
    }, 0)

    const colors = items.map(function pickColor(_, i) {
        return theme.brandColors[i % theme.brandColors.length]
    })

    const renderTooltip = useCallback(
        function renderDoughnutTooltip(
            t: TooltipModel<'doughnut'>
        ): React.ReactNode {
            const dp = t.dataPoints[0]
            if (!dp) return null
            const d = items[dp.dataIndex]
            if (!d) return null
            return (
                <div nve-layout="row gap:xs align:vertical-start">
                    <div
                        style={{
                            display: 'inline-block',
                            flexShrink: 0,
                            width: 12,
                            height: 12,
                            marginTop: 2,
                            borderRadius: 2,
                            backgroundColor: colors[dp.dataIndex],
                        }}
                    />
                    <span nve-text="body sm medium">
                        {d.name}: {d.count}
                    </span>
                </div>
            )
        },
        [items, colors]
    )

    const { plugin, node: tooltipNode } = useChartTooltip<'doughnut'>({
        theme,
        render: renderTooltip,
    })

    const chartData = useMemo(
        function buildChartData() {
            return {
                labels: items.map(function getLabel(d) {
                    return d.name
                }),
                datasets: [
                    {
                        data: items.map(function getCount(d) {
                            return d.count
                        }),
                        backgroundColor: colors,
                        borderWidth: 0,
                        hoverOffset: 4,
                    },
                ],
            }
        },
        [items, colors]
    )

    const options = useMemo(
        function buildOptions(): ChartOptions<'doughnut'> {
            return {
                responsive: true,
                maintainAspectRatio: false,
                cutout: '65%',
                plugins: {
                    ...plugin,
                    legend: { display: false },
                },
                animation: { duration: 300 },
            }
        },
        [plugin]
    )

    const headerContent = (
        <nve-button-group
            behavior-select="single"
            aria-label="View mode"
            style={{ marginLeft: 'auto' }}
        >
            <nve-button
                container="flat"
                {...(mode === 'script' ? { selected: true } : {})}
                onClick={function onScriptClick() {
                    setMode('script')
                }}
            >
                By Script
            </nve-button>
            <nve-button
                container="flat"
                {...(mode === 'workflow' ? { selected: true } : {})}
                onClick={function onWorkflowClick() {
                    setMode('workflow')
                }}
            >
                By Type
            </nve-button>
        </nve-button-group>
    )

    return (
        <div style={{ width: '100%', height: '100%' }}>
            <ChartCard
                title="Active Workflows"
                state={total > 0 ? { status: 'data' } : { status: 'no-data' }}
                height={height}
                fillHeight
                headerContent={headerContent}
            >
                <div
                    style={{
                        display: 'flex',
                        flexDirection: 'row',
                        gap: '16px',
                        height: '100%',
                        alignItems: 'center',
                    }}
                >
                    <div
                        style={{
                            position: 'relative',
                            flex: '0 0 auto',
                            width: `${DOUGHNUT_SIZE}px`,
                            height: `${DOUGHNUT_SIZE}px`,
                        }}
                    >
                        <Doughnut data={chartData} options={options} />
                        <div
                            style={{
                                position: 'absolute',
                                inset: 0,
                                display: 'flex',
                                flexDirection: 'column',
                                alignItems: 'center',
                                justifyContent: 'center',
                                pointerEvents: 'none',
                            }}
                        >
                            <span nve-text="heading large">{total}</span>
                            <span nve-text="body sm muted">running</span>
                        </div>
                        {tooltipNode}
                    </div>
                    <div
                        style={{
                            flex: '1 1 0',
                            minWidth: 0,
                            display: 'flex',
                            flexDirection: 'column',
                            gap: '6px',
                        }}
                    >
                        {items.map(function renderLegendItem(d, i) {
                            return (
                                <div
                                    key={d.name}
                                    style={{
                                        display: 'flex',
                                        alignItems: 'center',
                                        gap: '8px',
                                        minWidth: 0,
                                    }}
                                >
                                    <div
                                        style={{
                                            width: 10,
                                            height: 10,
                                            borderRadius: 2,
                                            backgroundColor: colors[i],
                                            flexShrink: 0,
                                        }}
                                    />
                                    <span
                                        nve-text="body sm"
                                        style={{
                                            flex: 1,
                                            overflow: 'hidden',
                                            textOverflow: 'ellipsis',
                                            whiteSpace: 'nowrap',
                                            cursor: 'default',
                                        }}
                                        onMouseEnter={function onEnter(e) {
                                            if (hideTooltipTimer.current)
                                                clearTimeout(
                                                    hideTooltipTimer.current
                                                )
                                            const el = e.currentTarget
                                            if (!isTextTruncated(el)) {
                                                setLegendTooltip(null)
                                                return
                                            }
                                            setLegendTooltip({
                                                name: d.name,
                                                x: e.clientX,
                                                y: e.clientY,
                                            })
                                        }}
                                        onMouseMove={function onMove(e) {
                                            const el = e.currentTarget
                                            if (!isTextTruncated(el)) return
                                            setLegendTooltip({
                                                name: d.name,
                                                x: e.clientX,
                                                y: e.clientY,
                                            })
                                        }}
                                        onMouseLeave={function onLeave() {
                                            hideTooltipTimer.current =
                                                setTimeout(function hide() {
                                                    setLegendTooltip(null)
                                                }, 50)
                                        }}
                                    >
                                        {d.name}
                                    </span>
                                    <span
                                        nve-text="body sm muted"
                                        style={{ flexShrink: 0 }}
                                    >
                                        {d.count}
                                    </span>
                                </div>
                            )
                        })}
                    </div>
                </div>
            </ChartCard>
            <LegendTooltip
                label={legendTooltip?.name ?? null}
                clientX={legendTooltip?.x ?? 0}
                clientY={legendTooltip?.y ?? 0}
            />
        </div>
    )
}
