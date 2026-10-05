// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useCallback, useState } from 'react'
import type { ChartLegendProps } from './ChartLegend'
import type { LegendDataset } from './chart-types'

type UseChartLegendOptions = {
    datasets: LegendDataset[]
    showLegend?: boolean
    onVisibleDatasetsChange?: (visibleLabels: string[]) => void
}

type UseChartLegendResult = {
    hidden: Set<number>
    legendProps: ChartLegendProps | null
}

function initialHiddenFrom(datasets: LegendDataset[]): Set<number> {
    const initial = new Set<number>()
    datasets.forEach((ds, i) => {
        if (ds.hidden) initial.add(i)
    })
    return initial
}

// Identity used for reset — a change in label list (count or order) or any
// dataset's initial hidden flag triggers a fresh derivation of hidden state.
// Intra-list data-only updates (color, data points) leave visibility untouched.
function signatureOf(datasets: LegendDataset[]): string {
    return datasets.map((d) => `${d.label}:${d.hidden ?? false}`).join('\x00')
}

/**
 * Owns the legend's visibility state. Returns `hidden` for the chart's
 * data memo to mark `dataset.hidden`, and `legendProps` ready to spread
 * onto `<ChartLegend>`. `legendProps` is `null` when the legend should
 * not render (showLegend disabled or no datasets).
 *
 * Reset semantics: when the dataset signature (label list or any `hidden` flag)
 * changes, hidden state resets — re-derived from `dataset.hidden`.
 *
 * `onVisibleDatasetsChange` fires synchronously inside the click
 * handler to preserve same-tick semantics for URL sync, clipboard, and
 * other gesture-gated callers.
 */
export function useChartLegend({
    datasets,
    showLegend = true,
    onVisibleDatasetsChange,
}: UseChartLegendOptions): UseChartLegendResult {
    const labels = datasets.map((d) => d.label)
    if (new Set(labels).size !== labels.length) {
        const dupe = labels.find((l, i) => labels.indexOf(l) !== i)
        console.error(`useChartLegend: duplicate dataset label "${dupe}"`)
    }

    const datasetSignature = signatureOf(datasets)
    const [prevSignature, setPrevSignature] = useState(datasetSignature)
    const [hidden, setHidden] = useState<Set<number>>(() =>
        initialHiddenFrom(datasets)
    )

    // Adjust state during render (React-canonical pattern for "reset on
    // prop change", https://react.dev/reference/react/useState).
    if (prevSignature !== datasetSignature) {
        setPrevSignature(datasetSignature)
        setHidden(initialHiddenFrom(datasets))
    }

    const handleChange = useCallback(
        (next: Set<number>): void => {
            setHidden(next)
            if (onVisibleDatasetsChange) {
                const labels: string[] = []
                for (let i = 0; i < datasets.length; i++) {
                    if (!next.has(i)) labels.push(datasets[i].label)
                }
                onVisibleDatasetsChange(labels)
            }
        },
        [datasets, onVisibleDatasetsChange]
    )

    const visible = showLegend && datasets.length > 0
    const legendProps: ChartLegendProps | null = visible
        ? { datasets, hidden, onChange: handleChange }
        : null

    return { hidden, legendProps }
}
