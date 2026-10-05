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
 * Scatter chart for per-node metric data points.
 * One dataset per hostname; NVE brand colors cycle across series.
 * Legend is truncated at MAX_LEGEND_ITEMS with an "and N more" indicator.
 */

import type { ChartConfiguration } from 'chart.js'
import {
    BaseCartesianChart,
    type BaseCartesianChartOptions,
    crosshairPlugin,
} from './base-cartesian-chart'
import type { TimeUnit } from './base-chart'

const MAX_LEGEND_ITEMS = 20
const SCATTER_POINT_RADIUS = 3
const SCATTER_POINT_HOVER_RADIUS = 6

export type ScatterDataPoint = { x: number; y: number }

export type ScatterDataset = {
    label: string
    data: ScatterDataPoint[]
    color?: string
}

export type ScatterChartOptions = BaseCartesianChartOptions<ScatterDataset> & {
    unit?: string
}

export class ScatterChart extends BaseCartesianChart<
    'scatter',
    ScatterDataset[],
    ScatterChartOptions
> {
    constructor(options: ScatterChartOptions) {
        const hasData = (options.datasets ?? []).some(
            (ds) => ds.data.length > 0
        )
        if (!options.datasets) options.datasets = []
        super(options)
        if (!hasData) this.setOverlayState('loading')
        this.initializeLegend()
        this.initializeTooltip()
    }

    protected override createChartConfig(): ChartConfiguration<'scatter'> {
        return {
            type: 'scatter',
            data: { datasets: [] },
            options: {
                ...this.createBaseChartOptions(),
                interaction: {
                    mode: 'nearest',
                    intersect: true,
                },
                scales: {
                    x: {
                        type: 'time',
                        time: { unit: this.timeUnit },
                        ticks: this.createXAxisTicksConfig(),
                        border: this.createXAxisBorderConfig(),
                        grid: this.createXAxisGridConfig(),
                    },
                    y: this.createYAxisConfig(),
                },
            },
            plugins: [crosshairPlugin],
        }
    }

    public override async update(
        fetcher: () => Promise<ScatterDataset[]>,
        options?: { timeUnit?: TimeUnit }
    ): Promise<ScatterDataset[] | null> {
        this.lastUpdateRetry = () => this.update(fetcher, options)
        this.setHeaderLoading(true)
        if (options?.timeUnit) {
            this.setXAxisTimeUnit(options.timeUnit)
        }
        try {
            const datasets = await fetcher()
            this.updateData(datasets)
            this.updateHeaderContent(datasets)
            return datasets
        } catch (error) {
            const message =
                error instanceof Error ? error.message : String(error)
            this.showError(message, () => this.update(fetcher, options))
            throw error
        } finally {
            this.setHeaderLoading(false)
        }
    }

    public override updateData(datasets: ScatterDataset[]): void {
        const hasData = datasets.some((ds) => ds.data.length > 0)
        if (!hasData) {
            this.setOverlayState('no-data', { onRetry: this.lastUpdateRetry })
            return
        }
        this.setOverlayState(null)
        this.options.datasets = datasets
        const colors = this.getBrandColors()
        this.chart.data.datasets = datasets.map(
            function buildScatterDataset(ds, i) {
                const color = ds.color ?? colors[i % colors.length]
                return {
                    label: ds.label,
                    data: ds.data,
                    backgroundColor: color,
                    pointRadius: SCATTER_POINT_RADIUS,
                    pointHoverRadius: SCATTER_POINT_HOVER_RADIUS,
                }
            }
        )
        this.chart.update()
        this.renderLegend()
    }

    protected override renderLegend(): void {
        if (!this.legendContainer || !this.options.datasets) return
        const container = this.legendContainer
        container.innerHTML = ''
        const datasets = this.options.datasets
        const visible = datasets.slice(0, MAX_LEGEND_ITEMS)
        visible.forEach((ds, i) => {
            container.appendChild(this.createLegendItem(ds, i))
        })
        if (datasets.length > MAX_LEGEND_ITEMS) {
            const more = document.createElement('span')
            more.setAttribute('nve-text', 'body sm muted')
            more.textContent = `and ${datasets.length - MAX_LEGEND_ITEMS} more`
            container.appendChild(more)
        }
    }

    protected override handleTooltipMove(e: MouseEvent): void {
        const points = this.chart.getElementsAtEventForMode(
            e,
            'nearest',
            { intersect: true },
            false
        )

        if (points.length > 0 && this.tooltipTrigger && this.tooltipContent) {
            const { index, datasetIndex } = points[0]
            const containerRect = this.container.getBoundingClientRect()
            this.tooltipTrigger.style.left = `${e.clientX - containerRect.left + 12}px`
            this.tooltipTrigger.style.top = `${e.clientY - containerRect.top}px`

            // No lastDataIndex cache gate: datasetIndex changes across points
            // at the same x position, so always rebuild to avoid stale content.
            this.lastDataIndex = index
            const ds = this.options.datasets?.[datasetIndex]
            const pt = ds?.data[index]
            if (ds && pt) {
                const date = new Date(pt.x).toLocaleString('en-US', {
                    month: 'short',
                    day: 'numeric',
                    year: 'numeric',
                    hour: '2-digit',
                    minute: '2-digit',
                    hour12: false,
                    timeZone: this.userTimezone,
                })
                const colors = this.getBrandColors()
                const color = ds.color ?? colors[datasetIndex % colors.length]
                const unit = this.options.unit ? ` ${this.options.unit}` : ''
                this.tooltipContent.innerHTML = `<div nve-layout="column gap:xs">
                    <span nve-text="body sm medium">${date}</span>
                    ${this.createSeriesItemHTML(color, `${this.escapeHtml(ds.label)}: <strong>${pt.y}${this.escapeHtml(unit)}</strong>`)}
                </div>`
            }

            this.chart.setActiveElements(points)
            this.chart.update('none')

            if (!this.tooltipVisible) {
                this.tooltipVisible = true
                if (!this.tooltipElement?.matches(':popover-open')) {
                    this.tooltipElement?.showPopover()
                }
            }
        } else {
            this.lastDataIndex = -1
            this.hideTooltip()
        }
    }
}

export type { TimeUnit }
