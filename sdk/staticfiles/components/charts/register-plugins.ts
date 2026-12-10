// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * Chart.js plugin registration for the box plot chart type. Imported by
 * BoxPlotChart.tsx (the sole consumer) — Vite tree-shakes the plugin out
 * of pages that don't render box plots.
 *
 * If another plugin-based chart type lands later (violin, matrix,
 * sankey), give it its own register-* module and import it from the
 * component that uses it.
 */

import { Chart as ChartJS, CategoryScale, LinearScale, Tooltip } from 'chart.js'
import {
    BoxPlotController,
    BoxAndWiskers,
} from '@sgratzl/chartjs-chart-boxplot'

ChartJS.register(
    BoxPlotController,
    BoxAndWiskers,
    CategoryScale,
    LinearScale,
    Tooltip
)
