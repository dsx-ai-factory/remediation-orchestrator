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
 * Chart.js palette and theme-token names used by React chart components.
 * Single source of truth for the categorical color ramp and typography
 * defaults — keep in sync with the NVE theme tokens listed below.
 */

export const BRAND_COLOR_VARS = [
    '--nve-sys-visualization-categorical-grass',
    '--nve-sys-visualization-categorical-cyan',
    '--nve-sys-visualization-categorical-rose',
    '--nve-sys-visualization-categorical-amber',
    '--nve-sys-visualization-categorical-violet',
    '--nve-sys-visualization-categorical-pear',
    '--nve-sys-visualization-categorical-seafoam',
    '--nve-sys-visualization-categorical-nova',
    '--nve-sys-visualization-categorical-lavender',
    '--nve-sys-visualization-categorical-pumpkin',
] as const

export const DEFAULT_CHART_HEIGHT = 250

export const LEGEND_ROW_HEIGHT = 24

export const DEFAULT_FONT_FAMILY = 'NVIDIA Sans, system-ui, sans-serif'

export const CROSSHAIR_LINE_WIDTH = 1
export const CROSSHAIR_LINE_DASH: [number, number] = [3, 3]

// Alpha keeps data points readable through the reference band shading; the
// bound lines draw at full opacity.
export const BAND_FILL_ALPHA = 0.15
export const BAND_LINE_WIDTH = 1
export const BAND_LINE_DASH: [number, number] = [4, 4]

export const HOVER_DOT_RADIUS = 6
export const HOVER_DOT_BORDER_WIDTH = 1
