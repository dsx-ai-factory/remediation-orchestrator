// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Half-doughnut gauge chart. Renders a value as centered text inside an arc
 * of colored threshold segments. Each segment is hoverable with a tooltip
 * showing its label and range. Use for single-value indicators with
 * categorical zones (e.g. cluster health, utilization band).
 *
 * Segment colors must be literal color strings (hex, rgb, named) — Chart.js
 * draws to canvas and cannot resolve CSS custom properties at paint time.
 */

import { useCallback, useId, useMemo } from 'react'
import { Doughnut } from 'react-chartjs-2'
import {
    Chart as ChartJS,
    ArcElement,
    DoughnutController,
    Tooltip,
    type ChartOptions,
    type TooltipModel,
} from 'chart.js'
import type { GaugeSegment } from './chart-types'
import { useChartTheme } from './useChartTheme'
import { useChartTooltip } from './chart-tooltip'

ChartJS.register(ArcElement, DoughnutController, Tooltip)

type GaugeChartProps = {
    title: string
    /** When provided, renders an info icon next to the title that surfaces this text on hover/focus. */
    infoTooltip?: string
    height?: number
    testId?: string
    value: number
    segments: GaugeSegment[]
    valueFormatter?: (v: number) => string
    rangeFormatter?: (v: number) => string
}

const DEFAULT_HEIGHT = 180
// Decimal precision used by the default formatters. Override `valueFormatter`
// or `rangeFormatter` on the call site for non-percent or differently-rounded
// gauges.
const DEFAULT_DECIMAL_PLACES = 1

function defaultFormatValue(v: number): string {
    return `${v.toFixed(DEFAULT_DECIMAL_PLACES)}%`
}

function defaultFormatRange(v: number): string {
    return `${v.toFixed(DEFAULT_DECIMAL_PLACES)}%`
}

export function GaugeChart({
    title,
    infoTooltip,
    height = DEFAULT_HEIGHT,
    testId,
    value,
    segments,
    valueFormatter = defaultFormatValue,
    rangeFormatter = defaultFormatRange,
}: GaugeChartProps) {
    const theme = useChartTheme()
    const reactId = useId()
    const tooltipId = `gauge-info-${reactId.replace(/:/g, '')}`

    const renderGaugeTooltip = useCallback(
        function renderGaugeTooltip(t: TooltipModel<'doughnut'>) {
            const dp = t.dataPoints[0]
            if (!dp) return null
            const seg = segments[dp.dataIndex]
            if (!seg) return null
            const hasNodeList = seg.tooltip !== undefined
            const body = hasNodeList
                ? seg.tooltip!
                : `${seg.label}: ${rangeFormatter(seg.range[1] - seg.range[0])}`
            const lines = body.split(', ')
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
                            backgroundColor: seg.color,
                        }}
                    />
                    <div nve-layout="column gap:xxs">
                        {hasNodeList && (
                            <span nve-text="body sm bold">{seg.label}</span>
                        )}
                        {lines.map(function renderLine(
                            line: string,
                            i: number
                        ) {
                            return (
                                <span key={i} nve-text="body sm medium">
                                    {line}
                                </span>
                            )
                        })}
                    </div>
                </div>
            )
        },
        [segments, rangeFormatter]
    )

    const { plugin, node: tooltipNode } = useChartTooltip<'doughnut'>({
        theme,
        render: renderGaugeTooltip,
    })

    const data = useMemo(
        function buildData() {
            return {
                labels: segments.map(function getLabel(s) {
                    return s.label
                }),
                datasets: [
                    {
                        data: segments.map(function getSize(s) {
                            return s.range[1] - s.range[0]
                        }),
                        backgroundColor: segments.map(function getColor(s) {
                            return s.color
                        }),
                        borderWidth: 0,
                        hoverOffset: 4,
                    },
                ],
            }
        },
        [segments]
    )

    const options = useMemo(
        function buildOptions(): ChartOptions<'doughnut'> {
            return {
                responsive: true,
                maintainAspectRatio: false,
                circumference: 180,
                rotation: 270,
                cutout: '70%',
                plugins: {
                    ...plugin,
                    legend: { display: false },
                },
                animation: { duration: 300 },
            }
        },
        [plugin]
    )

    return (
        <nve-card data-testid={testId} style={{ height: '100%' }}>
            <nve-card-content>
                <div nve-layout="column gap:sm">
                    <div
                        nve-layout="row gap:xxs align:vertical-center"
                        style={{ justifyContent: 'center', width: '100%' }}
                    >
                        <span nve-text="label sm muted uppercase">{title}</span>
                        {infoTooltip ? (
                            <>
                                <nve-icon-button
                                    interestfor={tooltipId}
                                    container="flat"
                                    icon-name="information-circle-stroke"
                                    size="sm"
                                    aria-label={`About ${title}`}
                                />
                                <nve-tooltip id={tooltipId} position="top">
                                    {infoTooltip}
                                </nve-tooltip>
                            </>
                        ) : null}
                    </div>
                    <div
                        style={{
                            display: 'flex',
                            justifyContent: 'center',
                            width: '100%',
                        }}
                    >
                        <div
                            style={{
                                position: 'relative',
                                width: '100%',
                                maxWidth: `${height * 2}px`,
                                height: `${height}px`,
                            }}
                        >
                            <Doughnut data={data} options={options} />
                            <div
                                style={{
                                    position: 'absolute',
                                    left: 0,
                                    right: 0,
                                    bottom: '8%',
                                    textAlign: 'center',
                                    pointerEvents: 'none',
                                }}
                            >
                                <span nve-text="heading large">
                                    {valueFormatter(value)}
                                </span>
                            </div>
                            {tooltipNode}
                        </div>
                    </div>
                </div>
            </nve-card-content>
        </nve-card>
    )
}
