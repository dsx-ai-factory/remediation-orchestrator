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
 * Base class for Cartesian charts with X and Y axes (line, bar, etc.)
 * Extends BaseChart with shared axis configuration and theming
 */

import type { Chart, ChartType } from 'chart.js'
import { BaseChart, type BaseChartOptions, type TimeUnit } from './base-chart'

// Crosshair styling constants
const CROSSHAIR_LINE_WIDTH = 1
const CROSSHAIR_LINE_DASH = [3, 3]
const HOVER_DOT_RADIUS = 6
const HOVER_DOT_BORDER_WIDTH = 1

function getCrosshairColor(): string {
    return (
        getComputedStyle(document.documentElement)
            .getPropertyValue('--nve-sys-text-muted-color')
            .trim() || 'rgba(128, 128, 128, 0.5)'
    )
}

function getDotBorderColor(): string {
    return (
        getComputedStyle(document.documentElement)
            .getPropertyValue('--nve-sys-layer-container-background')
            .trim() || '#fff'
    )
}

// Crosshair plugin for Cartesian charts (line and bar)
// Draws vertical dashed line on hover; dots only for line charts
export const crosshairPlugin = {
    id: 'crosshair',
    afterDatasetsDraw: (chart: Chart) => {
        const activeElements = chart.getActiveElements()
        if (activeElements.length === 0) return

        const ctx = chart.ctx
        const x = activeElements[0].element.x
        const { top: topY, bottom: bottomY } = chart.scales.y

        ctx.save()

        // Draw vertical dashed line
        ctx.beginPath()
        ctx.moveTo(x, topY)
        ctx.lineTo(x, bottomY)
        ctx.lineWidth = CROSSHAIR_LINE_WIDTH
        ctx.strokeStyle = getCrosshairColor()
        ctx.setLineDash(CROSSHAIR_LINE_DASH)
        ctx.stroke()

        // Draw dots at data points (line charts only)
        if ('type' in chart.config && chart.config.type === 'line') {
            ctx.setLineDash([]) // Reset to solid line for circles
            activeElements.forEach((activeElement) => {
                const dataset = chart.data.datasets[activeElement.datasetIndex]
                const { x, y } = activeElement.element

                ctx.beginPath()
                ctx.arc(x, y, HOVER_DOT_RADIUS, 0, 2 * Math.PI)
                ctx.fillStyle = (dataset.borderColor as string) || '#000'
                ctx.fill()

                ctx.beginPath()
                ctx.arc(x, y, HOVER_DOT_RADIUS, 0, 2 * Math.PI)
                ctx.strokeStyle = getDotBorderColor()
                ctx.lineWidth = HOVER_DOT_BORDER_WIDTH
                ctx.stroke()
            })
        }

        ctx.restore()
    },
}

/** Minimal dataset interface for legend rendering */
export type LegendDataset = {
    label: string
    color?: string
}

export type BaseCartesianChartOptions<
    TDataset extends LegendDataset = LegendDataset,
> = BaseChartOptions<TDataset[]> & {
    datasets: TDataset[] | null
    /** X-axis type: 'time' for time-series data, 'category' for categorical labels. Defaults to 'time'. */
    xAxisType?: 'time' | 'category'
    /** Time unit for X-axis (only used when xAxisType is 'time'). Defaults to 'day'. */
    xAxisTimeUnit?: TimeUnit
    /** Label/title for X-axis (useful for category mode) */
    xAxisLabel?: string
    yAxisLabel?: string
    /** Whether the Y-axis should start at zero. Defaults to true. */
    beginAtZero?: boolean
    valueFormatter?: (value: number) => string
    valueIntervalMs?: number // For tooltip date range display (e.g., 24 hours)
    /** Custom content renderer for legend items. Color swatch is handled by the chart. */
    renderLegendItemContent?: (dataset: TDataset, index: number) => HTMLElement
}

export abstract class BaseCartesianChart<
    TType extends ChartType,
    TData,
    TOptions extends BaseCartesianChartOptions<any> & BaseChartOptions<TData>,
> extends BaseChart<TType, TData, TOptions> {
    protected timeUnit: TimeUnit
    protected lastDataIndex = -1

    constructor(options: TOptions) {
        super(options)
        this.timeUnit = options.xAxisTimeUnit || 'day'
    }

    // --- Tooltip Date/Label Formatting ---

    /** Returns true if X-axis is in category mode */
    protected isCategoryMode(): boolean {
        return this.options.xAxisType === 'category'
    }

    /**
     * Formats the X-axis value for tooltip display.
     * For category mode, returns the string label as-is.
     * For time mode, formats as a localized date string.
     */
    protected formatTooltipXValue(value: Date | string): string {
        // For category mode, just return the string label
        if (typeof value === 'string') {
            return value
        }

        // Time mode: format as date
        if (this.options.valueIntervalMs) {
            // Show date range when interval is specified
            const endDate = new Date(
                value.getTime() + this.options.valueIntervalMs
            )
            const formatOptions: Intl.DateTimeFormatOptions = {
                month: 'short',
                day: 'numeric',
                year: 'numeric',
                hour: '2-digit',
                minute: '2-digit',
                hour12: false,
                timeZone: this.userTimezone,
            }
            const startFormatted = value.toLocaleString('en-US', formatOptions)
            const endFormatted = endDate.toLocaleString('en-US', formatOptions)
            return `${startFormatted} - ${endFormatted}`
        }

        return value.toLocaleString('en-US', {
            weekday: 'short',
            month: 'short',
            day: 'numeric',
            year: 'numeric',
            timeZone: this.userTimezone,
        })
    }

    protected override handleTooltipLeave(): void {
        this.lastDataIndex = -1
        super.handleTooltipLeave()
    }

    // --- Legend Dataset Toggle/Isolate ---

    protected toggleDataset(index: number): void {
        const meta = this.chart.getDatasetMeta(index)
        meta.hidden = !meta.hidden
        this.chart.update()
        this.updateLegendOpacity()
        this.onDatasetVisibilityChange()
    }

    protected isolateDataset(index: number): void {
        const totalDatasets = this.chart.data.datasets.length

        const visibleCount = Array.from(
            { length: totalDatasets },
            (_, i) => !this.chart.getDatasetMeta(i).hidden
        ).filter(Boolean).length

        const isCurrentVisible = !this.chart.getDatasetMeta(index).hidden
        const isIsolated = visibleCount === 1 && isCurrentVisible

        if (isIsolated) {
            // Show all datasets
            for (let i = 0; i < totalDatasets; i++) {
                this.chart.getDatasetMeta(i).hidden = false
            }
        } else {
            // Hide all except clicked
            for (let i = 0; i < totalDatasets; i++) {
                this.chart.getDatasetMeta(i).hidden = i !== index
            }
        }

        this.chart.update()
        this.updateLegendOpacity()
        this.onDatasetVisibilityChange()
    }

    protected updateLegendOpacity(): void {
        if (!this.legendContainer) return

        const items = this.legendContainer.querySelectorAll('[role="button"]')
        items.forEach((item, index) => {
            const meta = this.chart.getDatasetMeta(index)
            const isHidden = meta.hidden ?? false
            const opacity = isHidden ? '0.5' : '1'
            ;(item as HTMLElement).style.opacity = opacity
            item.setAttribute('aria-pressed', isHidden ? 'false' : 'true')
        })
    }

    /** Override in subclasses to respond to dataset visibility changes */
    protected onDatasetVisibilityChange(): void {
        // Default: no-op. Subclasses can override.
    }

    // --- Legend Rendering ---

    protected initializeLegend(): void {
        if (this.options.showLegend === false) return

        this.legendContainer = this.createLegendContainer()
        this.cardContent.appendChild(this.legendContainer)
        this.renderLegend()
    }

    protected renderLegend(): void {
        if (!this.legendContainer) return

        this.legendContainer.innerHTML = ''

        this.options.datasets!.forEach((dataset, index) => {
            const legendItem = this.createLegendItem(dataset, index)
            this.legendContainer!.appendChild(legendItem)
        })
    }

    protected createLegendItem(
        dataset: LegendDataset,
        index: number
    ): HTMLElement {
        const colors = this.getBrandColors()
        const color = dataset.color || colors[index % colors.length]
        const isHidden = this.chart.getDatasetMeta(index).hidden ?? false
        const opacity = isHidden ? '0.5' : '1'

        const item = document.createElement('div')
        item.style.cursor = 'pointer'
        item.style.transition = 'opacity 0.2s'
        item.style.opacity = opacity
        item.setAttribute('nve-layout', 'row gap:xxs')
        item.setAttribute('role', 'button')
        item.setAttribute('aria-label', dataset.label)
        item.setAttribute('aria-pressed', isHidden ? 'false' : 'true')

        // Color swatch - use shared method from base chart
        const colorBox = this.createLegendColorSwatch(color)
        item.appendChild(colorBox)

        // Content: use custom renderer or default text
        const content = this.options.renderLegendItemContent
            ? this.options.renderLegendItemContent(dataset, index)
            : this.createLegendTextContent(dataset.label)
        item.appendChild(content)

        item.addEventListener('click', (e: MouseEvent) => {
            if (e.shiftKey) {
                this.toggleDataset(index)
            } else {
                this.isolateDataset(index)
            }
        })

        return item
    }

    // --- Shared Chart Options ---

    protected createBaseChartOptions(): Record<string, unknown> {
        return {
            responsive: true,
            maintainAspectRatio: false,
            animation: false,
            interaction: {
                mode: 'index',
                intersect: false,
            },
            plugins: {
                legend: { display: false },
                tooltip: { enabled: false },
            },
        }
    }

    // --- Shared X-Axis Configuration ---

    protected createXAxisConfig(): Record<string, unknown> {
        const isCategory = this.isCategoryMode()

        const config: Record<string, unknown> = {
            type: isCategory ? 'category' : 'time',
            ticks: isCategory
                ? this.createCategoryXAxisTicksConfig()
                : this.createXAxisTicksConfig(),
            border: this.createXAxisBorderConfig(),
            grid: this.createXAxisGridConfig(),
        }

        // Time-specific config
        if (!isCategory) {
            config.time = this.createXAxisTimeConfig()
        }

        // X-axis title/label (useful for category mode)
        if (this.options.xAxisLabel) {
            config.title = {
                display: true,
                text: this.options.xAxisLabel,
                color: this.getTextColor(),
                font: this.createFontConfig(),
            }
        }

        return config
    }

    /** Ticks config for category X-axis (simpler than time-based) */
    protected createCategoryXAxisTicksConfig(): Record<string, unknown> {
        return this.createTicksConfig({
            maxRotation: 0,
            minRotation: 0,
        })
    }

    protected createXAxisTimeConfig(): Record<string, unknown> {
        return {
            unit: this.timeUnit,
            tooltipFormat: 'd MMM yyyy',
        }
    }

    protected createXAxisTicksConfig(): Record<string, unknown> {
        return this.createTicksConfig({
            source: 'data',
            autoSkip: true,
            maxRotation: 0,
            minRotation: 0,
            padding: 4,
            callback: (value: number | string) => this.formatXAxisTick(value),
        })
    }

    protected formatXAxisTick(value: number | string): string {
        const date = new Date(value)
        const tz = this.userTimezone

        if (this.timeUnit === 'day' || this.timeUnit === 'week') {
            return date.toLocaleDateString('en-US', {
                month: 'short',
                day: 'numeric',
                timeZone: tz,
            })
        }

        if (this.timeUnit === 'month') {
            return date.toLocaleDateString('en-US', {
                month: 'short',
                year: 'numeric',
                timeZone: tz,
            })
        }

        // For hour unit: show time, but show date at midnight
        const hours = parseInt(
            date.toLocaleTimeString('en-US', {
                hour: '2-digit',
                hour12: false,
                timeZone: tz,
            }),
            10
        )
        const minutes = parseInt(
            date.toLocaleTimeString('en-US', {
                minute: '2-digit',
                timeZone: tz,
            }),
            10
        )

        if (hours === 0 && minutes === 0) {
            return date.toLocaleDateString('en-US', {
                month: 'short',
                day: 'numeric',
                timeZone: tz,
            })
        }

        return date.toLocaleTimeString('en-US', {
            hour: '2-digit',
            minute: '2-digit',
            hour12: false,
            timeZone: tz,
        })
    }

    protected createXAxisGridConfig(): Record<string, unknown> {
        return {
            drawOnChartArea: false,
            drawTicks: true,
            tickLength: 4,
            tickColor: this.getTextColor(),
        }
    }

    protected createXAxisBorderConfig(): { color: string } {
        // X-axis border uses text color (not border color) for visibility
        return { color: this.getTextColor() }
    }

    // --- Shared Y-Axis Configuration ---

    protected createYAxisConfig(): Record<string, unknown> {
        return {
            beginAtZero: this.options.beginAtZero ?? true,
            title: this.createYAxisTitleConfig(),
            ticks: this.createYAxisTicksConfig(),
            border: this.createBorderConfig(),
            grid: this.createYAxisGridConfig(),
        }
    }

    protected createYAxisTitleConfig(): Record<string, unknown> | undefined {
        if (!this.options.yAxisLabel) return undefined
        return {
            display: true,
            text: this.options.yAxisLabel,
            color: this.getTextColor(),
            font: this.createFontConfig(),
        }
    }

    protected createYAxisTicksConfig(): Record<string, unknown> {
        const formatter = this.options.valueFormatter
        return this.createTicksConfig({
            precision: 0,
            callback: formatter
                ? (value: number | string) => {
                      const numValue =
                          typeof value === 'string' ? parseFloat(value) : value
                      return formatter(numValue)
                  }
                : undefined,
        })
    }

    protected createYAxisGridConfig(): Record<string, unknown> {
        return {
            display: true,
            color: this.getBorderColor(),
        }
    }

    // --- Theme Updates ---

    protected updateThemeColors(): void {
        this.updateScaleColors()

        const textColor = this.getTextColor()
        const borderColor = this.getBorderColor()
        const scales = this.getScales()

        if (scales?.x?.border) {
            scales.x.border.color = textColor
        }
        if (scales?.x?.grid) {
            scales.x.grid.tickColor = textColor
        }
        if (scales?.x?.title) {
            scales.x.title.color = textColor
        }

        if (scales?.y?.grid) {
            scales.y.grid.color = borderColor
        }

        this.chart.update('none')
    }

    // --- Time Unit Management ---

    public setXAxisTimeUnit(unit: TimeUnit): void {
        this.timeUnit = unit
        const scales = this.getScales()
        if (scales?.x?.time) {
            scales.x.time.unit = unit
        }
    }
}

// Re-export types for convenience
export type { TimeUnit }
