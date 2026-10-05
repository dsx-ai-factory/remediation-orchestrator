// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import {
    Chart as ChartJS,
    type Plugin,
    type Chart,
    type ChartType,
} from 'chart.js'
import type { ChartTheme } from './useChartTheme'
import {
    CROSSHAIR_LINE_WIDTH,
    CROSSHAIR_LINE_DASH,
    HOVER_DOT_RADIUS,
    HOVER_DOT_BORDER_WIDTH,
} from './chart-config'

export type CrosshairPluginOptions = { theme: ChartTheme }

// Chart.js plugin options are extended via interface module augmentation.
declare module 'chart.js' {
    interface PluginOptionsByType<TType extends ChartType> {
        crosshair?: CrosshairPluginOptions | false
    }
}

/**
 * Opt-in via `chart.options.plugins.crosshair = { theme }`. Without `theme`
 * in the chart's plugin options the plugin returns immediately, so the
 * global registration is safe for any Chart.js instance on the page
 * (including vanilla charts that don't set the option).
 */
const crosshairPlugin: Plugin = {
    id: 'crosshair',
    afterDatasetsDraw(chart: Chart): void {
        const cfg = chart.options.plugins?.crosshair as
            CrosshairPluginOptions | false | undefined
        if (!cfg || !cfg.theme) return
        const theme = cfg.theme

        const activeElements = chart.getActiveElements()
        if (activeElements.length === 0) return

        const ctx = chart.ctx
        const x =
            activeElements.reduce((sum, el) => sum + el.element.x, 0) /
            activeElements.length
        const yScale = chart.scales['y']
        if (!yScale) return
        const { top: topY, bottom: bottomY } = yScale

        ctx.save()

        ctx.beginPath()
        ctx.moveTo(x, topY)
        ctx.lineTo(x, bottomY)
        ctx.lineWidth = CROSSHAIR_LINE_WIDTH
        ctx.strokeStyle = theme.crosshairColor
        ctx.setLineDash(CROSSHAIR_LINE_DASH)
        ctx.stroke()

        if ('type' in chart.config && chart.config.type === 'line') {
            ctx.setLineDash([])
            activeElements.forEach((el) => {
                const dataset = chart.data.datasets[el.datasetIndex]
                const { x: ex, y: ey } = el.element

                ctx.beginPath()
                ctx.arc(ex, ey, HOVER_DOT_RADIUS, 0, 2 * Math.PI)
                ctx.fillStyle = (dataset.borderColor as string) || '#000'
                ctx.fill()

                ctx.beginPath()
                ctx.arc(ex, ey, HOVER_DOT_RADIUS, 0, 2 * Math.PI)
                ctx.strokeStyle = theme.dotBorderColor
                ctx.lineWidth = HOVER_DOT_BORDER_WIDTH
                ctx.stroke()
            })
        }

        ctx.restore()
    },
}

ChartJS.register(crosshairPlugin)
