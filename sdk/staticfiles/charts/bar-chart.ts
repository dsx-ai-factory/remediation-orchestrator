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
 * Reusable Bar Chart component using Chart.js
 * Supports both regular and stacked bar charts via configuration
 */

import type { ChartConfiguration, ChartDataset } from 'chart.js'
import {
    BaseCartesianChart,
    type BaseCartesianChartOptions,
    type TimeUnit,
    crosshairPlugin,
} from './base-cartesian-chart'

// Bar chart styling constants
const BAR_BORDER_WIDTH = 0
const BAR_BORDER_RADIUS = 2
/** Transparent border color in OKLCH color space (black with 0 opacity effect) */
const BAR_BORDER_COLOR = 'oklch(0% 0 0)'

/** Data point for bar chart - x can be Date (time mode) or string (category mode) */
export type BarChartDataPoint = { x: Date | string; y: number }

export type BarChartDataset = {
    label: string
    data: BarChartDataPoint[]
    color?: string
}

export type BarChartOptions = BaseCartesianChartOptions<BarChartDataset> & {
    stacked?: boolean
    /**
     * Custom color per bar based on data point.
     * If not provided, uses dataset color or brand colors.
     * Useful for conditional coloring (e.g., green/yellow/red based on value).
     */
    getBarColor?: (
        dataPoint: BarChartDataPoint,
        index: number,
        datasetIndex: number
    ) => string
    /**
     * Click handler for bar clicks.
     * Receives the data point, its index, and dataset index.
     */
    onClick?: (
        dataPoint: BarChartDataPoint,
        index: number,
        datasetIndex: number
    ) => void
    /**
     * Custom tooltip renderer. If provided, replaces the default tooltip content.
     * Receives the data point, index, dataset index, and total value across all datasets at that index.
     */
    renderTooltip?: (
        dataPoint: BarChartDataPoint,
        index: number,
        datasetIndex: number,
        total: number
    ) => string
}

export class BarChart extends BaseCartesianChart<
    'bar',
    BarChartDataset[],
    BarChartOptions
> {
    constructor(options: BarChartOptions) {
        const hasData =
            options.datasets?.some((ds) => ds.data.length > 0) ?? false
        if (!options.datasets) options.datasets = []
        super(options)

        if (!hasData) this.setOverlayState('loading')
        this.initializeLegend()
        this.initializeTooltip()
        this.initializeClickHandler()
    }

    private initializeClickHandler(): void {
        if (!this.options.onClick) return

        this.canvas.style.cursor = 'pointer'
        this.canvas.addEventListener('click', (event) => {
            const points = this.chart.getElementsAtEventForMode(
                event,
                'nearest',
                { intersect: true },
                false
            )
            if (points.length > 0) {
                const { index, datasetIndex } = points[0]
                const dataPoint =
                    this.options.datasets![datasetIndex].data[index]
                this.options.onClick!(dataPoint, index, datasetIndex)
            }
        })
    }

    protected override updateTooltipContent(dataIndex: number): void {
        if (!this.tooltipContent || dataIndex === this.lastDataIndex) return
        this.lastDataIndex = dataIndex

        const rawX = (
            this.chart.data.datasets[0].data[dataIndex] as unknown as {
                x: string | number
            }
        ).x
        const xValue = typeof rawX === 'string' ? rawX : new Date(rawX)
        this.tooltipContent.innerHTML = this.buildTooltipHTML(xValue, dataIndex)
    }

    private buildTooltipHTML(xValue: Date | string, dataIndex: number): string {
        // Calculate total across all datasets at this index
        let total = 0
        this.chart.data.datasets.forEach((dataset) => {
            const y = this.getPointValue(dataset.data[dataIndex])
            if (y !== undefined) {
                total += y
            }
        })

        // Use custom renderer if provided
        if (this.options.renderTooltip) {
            const dataPoint = this.options.datasets![0].data[dataIndex]
            return this.options.renderTooltip(dataPoint, dataIndex, 0, total)
        }

        // Default tooltip rendering
        const xDisplay = this.escapeHtml(this.formatTooltipXValue(xValue))
        const brandColors = this.getBrandColors()
        const formatter = this.options.valueFormatter

        let html = `<div nve-layout="column gap:xs">
            <span nve-text="body sm medium">${xDisplay}</span>`

        this.chart.data.datasets.forEach((dataset, i) => {
            const value = this.getPointValue(dataset.data[dataIndex])
            if (value === undefined) return
            const formattedValue = formatter
                ? formatter(value)
                : value.toLocaleString()

            // Get color: use per-bar color if getBarColor provided, else dataset/brand color
            let color: string
            if (this.options.getBarColor) {
                const originalPoint = this.options.datasets![i].data[dataIndex]
                color = this.options.getBarColor(originalPoint, dataIndex, i)
            } else {
                const bgColor = dataset.backgroundColor
                color = Array.isArray(bgColor)
                    ? bgColor[dataIndex] || brandColors[i % brandColors.length]
                    : (bgColor as string) || brandColors[i % brandColors.length]
            }

            const percentageText =
                this.options.stacked && total > 0
                    ? ` (${((value / total) * 100).toFixed(1)}%)`
                    : ''

            html += this.createSeriesItemHTML(
                color,
                `${this.escapeHtml(dataset.label ?? '')}: <strong>${formattedValue}${percentageText}</strong>`
            )
        })

        // Total row for stacked charts (hidden color box for alignment)
        if (this.options.stacked) {
            const formattedTotal = formatter
                ? formatter(total)
                : total.toLocaleString()
            html += this.createSeriesItemHTML(
                'transparent',
                `Total: <strong>${formattedTotal}</strong>`
            )
        }

        return `${html}</div>`
    }

    protected createChartConfig(): ChartConfiguration<'bar'> {
        const brandColors = this.getBrandColors()
        const isStacked = this.options.stacked ?? false
        const isCategory = this.isCategoryMode()

        const datasets = this.options.datasets!.map((ds, datasetIndex) => {
            const defaultColor =
                ds.color || brandColors[datasetIndex % brandColors.length]

            // Convert data points based on mode
            const chartData = ds.data.map((point) => {
                if (isCategory) {
                    // Category mode: x stays as string
                    return { x: point.x as string, y: point.y }
                } else {
                    // Time mode: convert Date to timestamp
                    return { x: (point.x as Date).getTime(), y: point.y }
                }
            })

            // Determine colors - use getBarColor callback if provided
            let backgroundColor: string | string[]
            let hoverBackgroundColor: string | string[]

            if (this.options.getBarColor) {
                const getColor = this.options.getBarColor
                backgroundColor = ds.data.map((point, index) =>
                    getColor(point, index, datasetIndex)
                )
                hoverBackgroundColor = backgroundColor
            } else {
                backgroundColor = defaultColor
                hoverBackgroundColor = defaultColor
            }

            return {
                label: ds.label,
                data: chartData,
                backgroundColor,
                hoverBackgroundColor,
                borderColor: BAR_BORDER_COLOR,
                hoverBorderColor: BAR_BORDER_COLOR,
                borderWidth: BAR_BORDER_WIDTH,
                borderRadius: BAR_BORDER_RADIUS,
            }
        })

        const labels = isCategory
            ? this.options.datasets![0]?.data.map((d) => d.x as string) || []
            : undefined

        return {
            type: 'bar',
            data: {
                labels: labels ?? [],
                datasets: datasets as unknown as ChartDataset<'bar'>[],
            },
            options: {
                ...this.createBaseChartOptions(),
                scales: {
                    x: {
                        ...this.createXAxisConfig(),
                        stacked: isStacked,
                        offset: true,
                    },
                    y: {
                        ...this.createYAxisConfig(),
                        stacked: isStacked,
                    },
                },
            },
            plugins: [crosshairPlugin],
        }
    }

    public updateData(datasets: BarChartDataset[]): void {
        this.options.datasets = datasets

        const hasData = datasets.some((ds) => ds.data.length > 0)
        if (!hasData) {
            this.setOverlayState('no-data', {
                onRetry: this.lastUpdateRetry,
            })
            return
        }
        this.setOverlayState(null)

        const brandColors = this.getBrandColors()
        const isCategory = this.isCategoryMode()

        // Update labels for category mode
        if (isCategory) {
            this.chart.data.labels =
                datasets[0]?.data.map((d) => d.x as string) || []
        }

        const chartDatasets = datasets.map((ds, datasetIndex) => {
            const defaultColor =
                ds.color || brandColors[datasetIndex % brandColors.length]

            // Convert data points based on mode
            const chartData = ds.data.map((point) => {
                if (isCategory) {
                    return { x: point.x as string, y: point.y }
                } else {
                    return { x: (point.x as Date).getTime(), y: point.y }
                }
            })

            // Determine colors
            let backgroundColor: string | string[]
            let hoverBackgroundColor: string | string[]

            if (this.options.getBarColor) {
                const getColor = this.options.getBarColor
                backgroundColor = ds.data.map((point, index) =>
                    getColor(point, index, datasetIndex)
                )
                hoverBackgroundColor = backgroundColor
            } else {
                backgroundColor = defaultColor
                hoverBackgroundColor = defaultColor
            }

            return {
                label: ds.label,
                data: chartData,
                backgroundColor,
                hoverBackgroundColor,
                borderColor: BAR_BORDER_COLOR,
                hoverBorderColor: BAR_BORDER_COLOR,
                borderWidth: BAR_BORDER_WIDTH,
                borderRadius: BAR_BORDER_RADIUS,
            }
        }) as unknown as ChartDataset<'bar'>[]
        this.chart.data.datasets = chartDatasets

        this.chart.update()
        this.renderLegend()
    }

    /** Update bar colors (useful after theme change with getBarColor) */
    public updateBarColors(): void {
        if (!this.options.getBarColor) return

        const getColor = this.options.getBarColor
        this.options.datasets!.forEach((ds, datasetIndex) => {
            const colors = ds.data.map((point, index) =>
                getColor(point, index, datasetIndex)
            )
            this.chart.data.datasets[datasetIndex].backgroundColor = colors
            this.chart.data.datasets[datasetIndex].hoverBackgroundColor = colors
        })

        this.chart.update('none')
    }

    protected override updateThemeColors(): void {
        super.updateThemeColors()

        // If using getBarColor, recalculate colors on theme change
        if (this.options.getBarColor) {
            this.updateBarColors()
        }
    }
}

// Re-export TimeUnit for consumers
export type { TimeUnit }
