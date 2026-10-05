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
import type { ReferenceBand } from './chart-types'
import {
    BAND_FILL_ALPHA,
    BAND_LINE_WIDTH,
    BAND_LINE_DASH,
} from './chart-config'

export type ReferenceBandPluginOptions = {
    theme: ChartTheme
    band: ReferenceBand
}

// Chart.js plugin options are extended via interface module augmentation.
declare module 'chart.js' {
    interface PluginOptionsByType<TType extends ChartType> {
        referenceBand?: ReferenceBandPluginOptions | false
    }
}

/**
 * Opt-in via `chart.options.plugins.referenceBand = { theme, band }`.
 * Without `theme` in the chart's plugin options the plugin returns
 * immediately, so the global registration is safe for any Chart.js instance
 * on the page (including charts that don't set the option).
 *
 * Draws before datasets so data points stay visible on top of the shading.
 * Band edges are clamped to the chart area: a bound outside the y-scale
 * still shades up to the edge instead of painting over the axes.
 */
const referenceBandPlugin: Plugin = {
    id: 'referenceBand',
    beforeDatasetsDraw(chart: Chart): void {
        const cfg = chart.options.plugins?.referenceBand as
            ReferenceBandPluginOptions | false | undefined
        if (!cfg || !cfg.theme) return
        // Also rejects NaN bounds — a malformed band draws nothing rather
        // than a mirrored or partial fill.
        if (!(cfg.band.min <= cfg.band.max)) return
        const yScale = chart.scales['y']
        if (!yScale) return
        const { left, right, top, bottom } = chart.chartArea

        const clamp = function clamp(px: number): number {
            return Math.min(Math.max(px, top), bottom)
        }
        const yUpper = clamp(yScale.getPixelForValue(cfg.band.max))
        const yLower = clamp(yScale.getPixelForValue(cfg.band.min))

        const ctx = chart.ctx
        ctx.save()
        ctx.globalAlpha = BAND_FILL_ALPHA
        ctx.fillStyle = cfg.theme.referenceBandColor
        ctx.fillRect(left, yUpper, right - left, yLower - yUpper)
        ctx.globalAlpha = 1
        ctx.strokeStyle = cfg.theme.referenceBandColor
        ctx.lineWidth = BAND_LINE_WIDTH
        ctx.setLineDash(BAND_LINE_DASH)
        for (const y of [yUpper, yLower]) {
            ctx.beginPath()
            ctx.moveTo(left, y)
            ctx.lineTo(right, y)
            ctx.stroke()
        }
        ctx.restore()
    },
}

ChartJS.register(referenceBandPlugin)
