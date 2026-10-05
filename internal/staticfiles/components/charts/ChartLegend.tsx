// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useCallback, type CSSProperties } from 'react'
import './ChartLegend.css'
import { LEGEND_ROW_HEIGHT } from './chart-config'
import type { LegendDataset } from './chart-types'
import { useChartTheme } from './useChartTheme'

export type ChartLegendProps = {
    datasets: LegendDataset[]
    hidden: Set<number>
    onChange: (hidden: Set<number>) => void
    maxRows?: number
    'data-testid'?: string
}

/**
 * Controlled legend. The parent (useChartLegend) owns `hidden` state
 * and receives the next set on each click via `onChange`. Click
 * isolates a dataset (or unisolates if already isolated); shift-click
 * toggles a single dataset. `onChange` fires synchronously inside the
 * click handler, in the same event tick — same-tick callers (URL sync,
 * clipboard, gesture-gated APIs) work without scheduling a render
 * first.
 *
 * Capped at `maxRows` rows (default 3) before scrolling. Increasing
 * maxRows trades chart area for legend height within the fixed card
 * height — pair with a larger `height` on ChartCard if needed.
 */
export function ChartLegend({
    datasets,
    hidden,
    onChange,
    maxRows = 3,
    'data-testid': testId,
}: ChartLegendProps) {
    const theme = useChartTheme()

    const handleChipActivate = useCallback(
        (i: number, shiftKey: boolean): void => {
            const datasetCount = datasets.length
            if (i < 0 || i >= datasetCount) return

            let next: Set<number>
            if (shiftKey) {
                next = new Set(hidden)
                if (next.has(i)) {
                    next.delete(i)
                } else {
                    next.add(i)
                }
            } else {
                const visibleCount = datasetCount - hidden.size
                const isIsolated = visibleCount === 1 && !hidden.has(i)
                next = new Set<number>()
                if (!isIsolated) {
                    for (let j = 0; j < datasetCount; j++) {
                        if (j !== i) next.add(j)
                    }
                }
            }

            onChange(next)
        },
        [hidden, datasets.length, onChange]
    )

    const containerStyle: CSSProperties = {
        maxHeight: `${LEGEND_ROW_HEIGHT * maxRows}px`,
    }

    return (
        <div
            className="chart-legend"
            style={containerStyle}
            data-testid={testId}
        >
            {datasets.map((ds, i) => {
                const color =
                    ds.color ?? theme.brandColors[i % theme.brandColors.length]
                const isItemHidden = hidden.has(i)
                return (
                    <button
                        key={i}
                        type="button"
                        className="chart-legend-chip"
                        aria-pressed={!isItemHidden}
                        aria-label={ds.label}
                        style={{ opacity: isItemHidden ? 0.5 : 1 }}
                        onClick={(e) => handleChipActivate(i, e.shiftKey)}
                    >
                        <div
                            className="chart-legend-swatch"
                            data-testid="chart-legend-swatch"
                            style={{ backgroundColor: color }}
                        />
                        <span nve-text="body sm medium">{ds.label}</span>
                    </button>
                )
            })}
        </div>
    )
}
