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
 * Box-and-whiskers chart for per-time-bucket metric distributions.
 * Uses @sgratzl/chartjs-chart-boxplot which augments Chart.js types
 * to include the 'boxplot' chart type after registration.
 * Outlier dots are rendered in the NVE danger color.
 */

import Chart from 'chart.js/auto'
import {
    BoxPlotController,
    BoxAndWiskers,
} from '@sgratzl/chartjs-chart-boxplot'
import type { ChartConfiguration } from 'chart.js'
import { BaseChart, type BaseChartOptions } from './base-chart'

// Must run before any BoxPlotChart instance is constructed.
Chart.register(BoxPlotController, BoxAndWiskers)

export type BoxBucketInput = {
    bucket: string
    w_min: number
    q1: number
    median: number
    q3: number
    w_max: number
    outliers: number[] | null
    items: number[] | null
}

export type BoxPlotChartOptions = BaseChartOptions<BoxBucketInput[]> & {
    yAxisLabel?: string
}

type BoxPlotPoint = {
    min: number
    q1: number
    median: number
    q3: number
    max: number
    outliers: number[]
}

export class BoxPlotChart extends BaseChart<
    // 'boxplot' is augmented into ChartType by @sgratzl/chartjs-chart-boxplot
    'boxplot',
    BoxBucketInput[],
    BoxPlotChartOptions
> {
    private lastHoveredIndex = -1

    constructor(options: BoxPlotChartOptions) {
        super(options)
        this.setOverlayState('loading')
        this.initializeTooltip()
    }

    protected override handleTooltipMove(e: MouseEvent): void {
        const points = this.chart.getElementsAtEventForMode(
            e,
            'nearest',
            { intersect: true },
            false
        )

        const formatVal = function formatVal(v: number): string {
            return Number.isFinite(v) ? v.toFixed(2) : '—'
        }

        if (points.length > 0 && this.tooltipTrigger && this.tooltipContent) {
            const { index } = points[0]
            const containerRect = this.container.getBoundingClientRect()
            this.tooltipTrigger.style.left = `${e.clientX - containerRect.left + 12}px`
            this.tooltipTrigger.style.top = `${e.clientY - containerRect.top}px`

            if (index !== this.lastHoveredIndex) {
                this.lastHoveredIndex = index
                const label =
                    (this.chart.data.labels?.[index] as string | undefined) ??
                    ''
                const pt = this.chart.data.datasets[0]?.data[
                    index
                ] as unknown as BoxPlotPoint | undefined

                if (pt) {
                    const outlierLine =
                        (pt.outliers?.length ?? 0) > 0
                            ? `<span nve-text="body sm" style="color: var(--nve-sys-color-danger)">Outliers: <strong>${(pt.outliers ?? []).map(formatVal).join(', ')}</strong></span>`
                            : ''
                    this.tooltipContent.innerHTML = `<div nve-layout="column gap:xs">
                        <span nve-text="body sm medium">${this.escapeHtml(label)}</span>
                        <span nve-text="body sm">Max: <strong>${formatVal(pt.max)}</strong></span>
                        <span nve-text="body sm">Q3: <strong>${formatVal(pt.q3)}</strong></span>
                        <span nve-text="body sm">Median: <strong>${formatVal(pt.median)}</strong></span>
                        <span nve-text="body sm">Q1: <strong>${formatVal(pt.q1)}</strong></span>
                        <span nve-text="body sm">Min: <strong>${formatVal(pt.min)}</strong></span>
                        ${outlierLine}
                    </div>`
                }
            }

            if (!this.tooltipVisible) {
                this.tooltipVisible = true
                if (!this.tooltipElement?.matches(':popover-open')) {
                    this.tooltipElement?.showPopover()
                }
            }
        } else {
            this.lastHoveredIndex = -1
            this.hideTooltip()
        }
    }

    protected override createChartConfig(): ChartConfiguration<'boxplot'> {
        const colors = this.getBrandColors()
        const accent = colors[0]
        return {
            type: 'boxplot',
            data: {
                labels: [],
                datasets: [
                    {
                        label: this.options.yAxisLabel ?? 'Value',
                        data: [],
                        // color-mix is required because NVE color tokens use oklch(...),
                        // not hex; appending a hex alpha suffix produces an invalid value.
                        backgroundColor: `color-mix(in srgb, ${accent} 25%, transparent)`,
                        hoverBackgroundColor: `color-mix(in srgb, ${accent} 40%, transparent)`,
                        borderColor: accent,
                        hoverBorderColor: accent,
                        outlierBackgroundColor: this.getDangerColor(),
                        outlierBorderColor: this.getDangerColor(),
                        outlierRadius: 5,
                        outlierHitRadius: 8,
                        itemRadius: 3,
                        itemBackgroundColor: `color-mix(in srgb, ${accent} 85%, transparent)`,
                        itemBorderColor: 'transparent',
                        itemHitRadius: 5,
                    },
                ],
            },
            options: {
                responsive: true,
                maintainAspectRatio: false,
                animation: false,
                plugins: {
                    legend: { display: false },
                    tooltip: { enabled: false },
                },
                scales: {
                    x: {
                        ticks: this.createTicksConfig({
                            maxRotation: 0,
                            minRotation: 0,
                        }),
                        border: this.createBorderConfig(),
                        grid: {
                            drawOnChartArea: false,
                            drawTicks: true,
                            tickLength: 4,
                            tickColor: this.getTextColor(),
                        },
                    },
                    y: {
                        beginAtZero: false,
                        title: this.options.yAxisLabel
                            ? {
                                  display: true,
                                  text: this.options.yAxisLabel,
                                  color: this.getTextColor(),
                                  font: this.createFontConfig(),
                              }
                            : { display: false },
                        ticks: this.createTicksConfig(),
                        border: this.createBorderConfig(),
                        grid: { color: this.getBorderColor() },
                    },
                },
            } as unknown as ChartConfiguration<'boxplot'>['options'],
        }
    }

    public override updateData(buckets: BoxBucketInput[]): void {
        if (buckets.length === 0) {
            this.setOverlayState('no-data', { onRetry: this.lastUpdateRetry })
            return
        }
        this.setOverlayState(null)

        this.chart.data.labels = buckets.map((b) => {
            return new Date(b.bucket).toLocaleDateString('en-US', {
                month: 'short',
                day: 'numeric',
                timeZone: this.userTimezone,
            })
        })
        this.chart.data.datasets[0].data = buckets.map(
            function buildBoxPlotDataPoint(b) {
                return {
                    min: b.w_min,
                    q1: b.q1,
                    median: b.median,
                    q3: b.q3,
                    max: b.w_max,
                    outliers: b.outliers ?? [],
                    items: b.items ?? [],
                }
            }
        )

        // The boxplot plugin excludes outlier dot positions from Chart.js's
        // automatic scale range calculation, causing outliers outside [wmin, wmax]
        // to render below the x-axis. Set explicit bounds covering all values.
        const allValues = buckets.flatMap(function collectValues(b) {
            return [
                b.w_min,
                b.w_max,
                b.q1,
                b.q3,
                b.median,
                ...(b.outliers ?? []),
            ]
        })
        const dataMin = allValues.reduce(function minVal(a, b) {
            return a < b ? a : b
        }, Infinity)
        const dataMax = allValues.reduce(function maxVal(a, b) {
            return a > b ? a : b
        }, -Infinity)
        const padding = (dataMax - dataMin) * 0.05 || 1
        const yScale = this.chart.options?.scales?.['y'] as
            Record<string, number> | undefined
        if (yScale) {
            yScale['min'] = dataMin - padding
            yScale['max'] = dataMax + padding
        }

        this.chart.update()
    }

    protected override updateThemeColors(): void {
        const textColor = this.getTextColor()
        const borderColor = this.getBorderColor()
        const scales = this.getScales()

        if (scales?.x?.ticks) scales.x.ticks.color = textColor
        if (scales?.x?.border) scales.x.border.color = borderColor
        if (scales?.x?.grid) scales.x.grid.tickColor = textColor
        if (scales?.y?.ticks) scales.y.ticks.color = textColor
        if (scales?.y?.title) scales.y.title.color = textColor
        if (scales?.y?.border) scales.y.border.color = borderColor
        if (scales?.y?.grid) scales.y.grid.color = borderColor
        this.chart.update('none')
    }

    private getDangerColor(): string {
        // Fallback for environments where CSS vars are unavailable (e.g., tests).
        return (
            getComputedStyle(document.documentElement)
                .getPropertyValue('--nve-sys-color-danger')
                .trim() || '#d32f2f'
        )
    }
}
