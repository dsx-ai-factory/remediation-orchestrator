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
 * Reusable Line Chart component using Chart.js
 */

import type { ChartConfiguration, ChartDataset } from 'chart.js'
import {
    BaseCartesianChart,
    type BaseCartesianChartOptions,
    type TimeUnit,
    crosshairPlugin,
} from './base-cartesian-chart'

const LINE_BORDER_WIDTH = 2
const LINE_TENSION = 0.4

export type LineChartDataPoint = { x: number | Date; y: number }

export interface LineChartDataset {
    label: string
    data: LineChartDataPoint[]
    color?: string
    hidden?: boolean
}

export type LineChartOptions = BaseCartesianChartOptions<LineChartDataset> & {
    xAxisType?: 'time' | 'linear'
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
}

export class LineChart extends BaseCartesianChart<
    'line',
    LineChartDataset[],
    LineChartOptions
> {
    constructor(options: LineChartOptions) {
        const hasData =
            options.datasets?.some((ds) => ds.data.length > 0) ?? false
        if (!options.datasets) options.datasets = []
        super(options)

        if (!hasData) this.setOverlayState('loading')
        this.initializeLegend()
        this.initializeTooltip()
    }

    protected override onDatasetVisibilityChange(): void {
        if (!this.options.onVisibleDatasetsChange) return

        const visibleLabels = this.options
            .datasets!.filter(
                (_, index) => !this.chart.getDatasetMeta(index).hidden
            )
            .map((ds) => ds.label)

        this.options.onVisibleDatasetsChange(visibleLabels)
    }

    protected override handleTooltipMove(e: MouseEvent): void {
        const points = this.chart.getElementsAtEventForMode(
            e,
            'index',
            { intersect: false },
            false
        )

        if (points.length > 0 && this.tooltipTrigger && this.tooltipContent) {
            const dataIndex = points[0].index
            const datasetIndex = points[0].datasetIndex

            const containerRect = this.container.getBoundingClientRect()
            const relativeX = e.clientX - containerRect.left + 12
            const relativeY = e.clientY - containerRect.top
            this.tooltipTrigger.style.left = `${relativeX}px`
            this.tooltipTrigger.style.top = `${relativeY}px`

            if (dataIndex !== this.lastDataIndex) {
                this.lastDataIndex = dataIndex
                const hoveredDataset = this.chart.data.datasets[datasetIndex]
                const hoveredPoint = hoveredDataset?.data[dataIndex] as
                    LineChartDataPoint | undefined
                const date =
                    hoveredPoint != null ? new Date(hoveredPoint.x) : new Date()
                this.tooltipContent.innerHTML = this.buildTooltipHTML(
                    date,
                    dataIndex
                )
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

    protected override hideTooltip(): void {
        if (!this.tooltipElement) return

        if (this.tooltipVisible) {
            this.tooltipVisible = false
            if (this.tooltipElement.matches(':popover-open')) {
                this.tooltipElement.hidePopover()
            }
            this.tooltipElement.setAttribute('position', 'right')
            this.tooltipElement.removeAttribute('anchor')
            void this.tooltipElement.offsetHeight
            this.tooltipElement.anchor = this.tooltipTrigger!
        }
        this.chart.setActiveElements([])
        this.chart.update('none')
    }

    private buildTooltipHTML(date: Date, dataIndex: number): string {
        const dateDisplay = this.formatTooltipXValue(date)

        let html = `<div nve-layout="column gap:xs">
            <span nve-text="body sm medium">${dateDisplay}</span>`

        const formatter = this.options.valueFormatter
        this.chart.data.datasets.forEach((dataset) => {
            const dataPoint = dataset.data[dataIndex] as
                LineChartDataPoint | undefined
            if (dataPoint == null) return
            const formattedValue = formatter
                ? formatter(dataPoint.y)
                : dataPoint.y
            html += this.createSeriesItemHTML(
                dataset.borderColor as string,
                `${dataset.label}: <strong>${formattedValue}</strong>`
            )
        })

        return `${html}</div>`
    }

    protected override createChartConfig(): ChartConfiguration<'line'> {
        const colors = this.getBrandColors()
        const datasets = this.createDatasets(colors)

        return {
            type: 'line',
            data: { datasets: datasets as ChartDataset<'line'>[] },
            options: {
                ...this.createBaseChartOptions(),
                elements: {
                    point: {
                        radius: 0,
                        hitRadius: 0,
                        hoverRadius: 0,
                        borderWidth: 0,
                        hoverBorderWidth: 0,
                        pointStyle: false as const,
                    },
                },
                scales: {
                    x: this.createLineXAxisConfig(),
                    y: this.createYAxisConfig(),
                },
            },
            plugins: [crosshairPlugin],
        }
    }

    private createDatasets(colors: string[]) {
        return this.options.datasets!.map((ds, index) => ({
            label: ds.label,
            data: ds.data,
            borderColor: ds.color || colors[index % colors.length],
            backgroundColor: 'transparent',
            borderWidth: LINE_BORDER_WIDTH,
            tension: LINE_TENSION,
            showLine: true,
            hidden: ds.hidden ?? false,
        }))
    }

    private createLineXAxisConfig(): Record<string, unknown> {
        return {
            ...this.createXAxisConfig(),
            type: this.options.xAxisType || 'time',
        }
    }

    public override async update(
        fetcher: () => Promise<LineChartDataset[]>,
        options?: { timeUnit?: TimeUnit }
    ): Promise<LineChartDataset[] | null> {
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
            throw error // Re-throw for global error logging
        } finally {
            this.setHeaderLoading(false)
        }
    }

    public override updateData(datasets: LineChartDataset[]): void {
        const hasData = datasets.some((ds) => ds.data.length > 0)
        if (!hasData) {
            this.setOverlayState('no-data', {
                onRetry: this.lastUpdateRetry,
            })
            return
        }
        this.setOverlayState(null)

        this.options.datasets = datasets
        const colors = this.getBrandColors()

        this.chart.data.datasets = datasets.map((ds, index) => ({
            label: ds.label,
            data: ds.data,
            borderColor: ds.color || colors[index % colors.length],
            backgroundColor: 'transparent',
            borderWidth: LINE_BORDER_WIDTH,
            tension: LINE_TENSION,
            pointRadius: 3,
            pointHoverRadius: 6,
            pointBackgroundColor: ds.color || colors[index % colors.length],
            pointBorderColor: '#fff',
            pointBorderWidth: 2,
            hidden: ds.hidden ?? false,
        })) as ChartDataset<'line'>[]

        datasets.forEach((ds, index) => {
            const meta = this.chart.getDatasetMeta(index)
            meta.hidden = ds.hidden ?? false
        })

        this.chart.update()

        if (!this.legendContainer && this.options.showLegend !== false) {
            this.legendContainer = this.createLegendContainer()
            this.cardContent.appendChild(this.legendContainer)
        }

        if (this.legendContainer) {
            this.renderLegend()
        }
    }
}

// Re-export TimeUnit for consumers
export type { TimeUnit }
