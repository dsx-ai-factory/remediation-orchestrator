// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useMemo } from 'react'
import { createRoot } from 'react-dom/client'
import { GaugeChart } from './components/charts/GaugeChart'
import { segmentsForPercentage, type Threshold } from './pct_gauge_helpers.js'

export type PctGaugeConfig = {
    mountId: string
    dataId: string
    title: string
    infoTooltip: string
    filledLabel: string
    remainderLabel: string
    noDataMessage: string
    thresholds: Threshold[]
    fallbackColor: string
    remainderColor: string
    // Extracts the gauge's numerator and denominator from the embedded JSON.
    // Return null when the payload is malformed; return a zero denom to render
    // the no-data state.
    //
    // Optional `filledSegmentTooltip` overrides the hover text on the filled
    // arc segment (default: "{filledLabel}: {percentage}%"). Useful when the
    // data-derived list is more informative than the bare percentage.
    //
    // Optional `remainderSegmentTooltip` does the same for the remainder arc.
    pickRatio: (raw: unknown) => {
        num: number
        denom: number
        infoTooltip?: string
        filledLabel?: string
        remainderLabel?: string
        filledSegmentTooltip?: string
        remainderSegmentTooltip?: string
    } | null
    // Override the center label. Default shows the percentage with one
    // decimal place. Set this when the absolute counts read more naturally
    // than the ratio (e.g., "3 / 12" for an overdue-with-provider gauge
    // where 1/1 would otherwise look catastrophic).
    formatValue?: (num: number, denom: number, percentage: number) => string
    // Canvas height in pixels. Defaults to 180. Pass the same value as the
    // adjacent line chart's canvas height to align card heights visually.
    height?: number
}

function readEmbeddedData(dataId: string): unknown {
    const el = document.getElementById(dataId)
    if (!el?.textContent?.trim()) return null
    try {
        return JSON.parse(el.textContent) as unknown
    } catch (e) {
        // Setup bug: marshalJS wrote a value, the trim() check saw text, but
        // JSON.parse rejected it. Surface loudly instead of falling through
        // to the no-data state and hiding a template/encoding mistake.
        throw new Error(
            `Failed to parse embedded JSON from #${dataId}: ${String(e)}`,
            { cause: e }
        )
    }
}

function PctGauge({ config }: { config: PctGaugeConfig }) {
    const raw = readEmbeddedData(config.dataId)
    const ratio = raw !== null ? config.pickRatio(raw) : null
    const percentage =
        ratio !== null && ratio.denom > 0
            ? (100 * ratio.num) / ratio.denom
            : null

    // Memoized so GaugeChart receives a stable `segments` reference across
    // hover re-renders. Without this, a new array on every render causes
    // Chart.js to re-render the chart, which re-fires the tooltip callback,
    // which triggers another state update — an infinite loop.
    const filledTip = ratio?.filledSegmentTooltip
    const remainderTip = ratio?.remainderSegmentTooltip
    const filledLabel = ratio?.filledLabel ?? config.filledLabel
    const remainderLabel = ratio?.remainderLabel ?? config.remainderLabel
    const segments = useMemo(
        function buildSegments() {
            if (percentage === null) return []
            const segs = segmentsForPercentage(percentage, {
                ...config,
                filledLabel,
                remainderLabel,
            })
            if (filledTip) {
                segs[0] = { ...segs[0], tooltip: filledTip }
            }
            if (remainderTip) {
                segs[segs.length - 1] = {
                    ...segs[segs.length - 1],
                    tooltip: remainderTip,
                }
            }
            return segs
        },
        [
            percentage,
            config,
            filledTip,
            remainderTip,
            filledLabel,
            remainderLabel,
        ]
    )

    if (percentage === null) {
        return (
            <div style={{ width: '100%', height: '100%' }}>
                <nve-card style={{ height: '100%' }}>
                    <nve-card-content>
                        <nve-alert status="accent">
                            {config.noDataMessage}
                        </nve-alert>
                    </nve-card-content>
                </nve-card>
            </div>
        )
    }

    const tooltip = ratio?.infoTooltip ?? config.infoTooltip

    const valueFormatter =
        config.formatValue && ratio
            ? function formatValueFromRatio() {
                  return config.formatValue!(ratio.num, ratio.denom, percentage)
              }
            : undefined

    return (
        <GaugeChart
            title={config.title}
            infoTooltip={tooltip}
            height={config.height ?? 180}
            value={percentage}
            segments={segments}
            valueFormatter={valueFormatter}
        />
    )
}

export function mountPctGauge(config: PctGaugeConfig): void {
    function mount(): void {
        const container = document.getElementById(config.mountId)
        if (!container) return
        const root = createRoot(container)
        root.render(<PctGauge config={config} />)
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', mount)
    } else {
        mount()
    }
}
