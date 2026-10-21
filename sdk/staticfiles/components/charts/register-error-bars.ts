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
 * Chart.js registration for the scatter-with-error-bars chart type used by the
 * forest plot. Imported by ForestPlotChart.tsx (the sole consumer) so Vite
 * tree-shakes it out of pages that don't render one. Mirrors register-plugins.ts.
 */

import { Chart as ChartJS, LinearScale, PointElement, Tooltip } from 'chart.js'
import {
    ScatterWithErrorBarsController,
    PointWithErrorBar,
} from 'chartjs-chart-error-bars'

// Self-register everything the forest plot needs (linear axes, point element,
// external tooltip) so it renders standalone, not only on pages that also
// bundle a line/scatter chart. Chart.js register is idempotent.
ChartJS.register(
    ScatterWithErrorBarsController,
    PointWithErrorBar,
    LinearScale,
    PointElement,
    Tooltip
)
