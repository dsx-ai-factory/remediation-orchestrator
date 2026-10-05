// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useCallback, useMemo, useState, type ReactNode } from 'react'
import type {
    Chart as ChartJS,
    ChartType,
    TooltipItem as ChartTooltipItem,
    TooltipModel,
} from 'chart.js'
import type { ChartTheme } from './useChartTheme'
import type { CartesianChartType, TooltipCtx, TooltipItem } from './chart-types'
import { ChartTooltip, type HoverState } from './ChartTooltip'

/**
 * Adapt Chart.js's tooltip model into the unified `TooltipCtx`. Chart.js
 * already filters hidden datasets and resolves `labelColors` per active
 * point — we rename fields and produce our own `formattedValue` from the
 * parsed y so chart-type-specific defaults (e.g. scatter's `(x, y)`
 * format) don't leak through.
 *
 * Concrete `CartesianChartType` (not a generic) so TypeScript evaluates
 * `UnionToIntersection<ParsedDataType<...>>` at the signature instead of
 * leaving it opaque inside the function body. Callers with a wider
 * generic (e.g. the hook's TType extends ChartType) cast at the call
 * site.
 */
function mapTooltipModelToCtx(
    tooltip: TooltipModel<CartesianChartType>,
    theme: ChartTheme,
    valueFormatter?: (v: number) => string
): TooltipCtx {
    const header = tooltip.title?.[0] || undefined
    const yScale = tooltip.chart.scales['y']
    const items: TooltipItem[] = tooltip.dataPoints.map((dp, i) => {
        const colors = tooltip.labelColors[i]
        const color =
            (colors?.backgroundColor as string) ||
            (colors?.borderColor as string) ||
            ''
        const raw = dp.raw
        const rawValue =
            typeof raw === 'number'
                ? raw
                : ((raw as { y?: number })?.y ?? dp.parsed?.y ?? NaN)
        let formattedValue: string
        if (!Number.isFinite(rawValue)) {
            formattedValue = dp.formattedValue
        } else if (valueFormatter) {
            formattedValue = valueFormatter(rawValue)
        } else if (yScale) {
            // Chart.js's y-axis tick formatter — matches what users see
            // on the axis and bypasses the scatter controller's `(x, y)`
            // default for `dp.formattedValue`.
            formattedValue = yScale.getLabelForValue(rawValue)
        } else {
            formattedValue = String(rawValue)
        }
        return {
            label: dp.dataset.label ?? '',
            color,
            rawValue,
            formattedValue,
        }
    })
    const total = items.reduce((sum, it) => sum + it.rawValue, 0)
    return {
        header,
        items,
        total: Number.isFinite(total) && total !== 0 ? total : undefined,
        theme,
    }
}

function getTooltipOptions<TType extends ChartType>({
    onExternal,
    formatTitle,
}: {
    onExternal: (context: {
        chart: ChartJS
        tooltip: TooltipModel<TType>
    }) => void
    formatTitle?: (rawX: unknown) => string
}) {
    function titleCallback(items: ChartTooltipItem<TType>[]): string {
        if (!formatTitle) return ''
        const rawX = (items[0]?.raw as { x?: unknown } | undefined)?.x
        return rawX == null ? '' : formatTitle(rawX)
    }
    return {
        enabled: false,
        external: onExternal,
        callbacks: formatTitle ? { title: titleCallback } : undefined,
    }
}

type UseChartTooltipReturn = {
    plugin: { tooltip: ReturnType<typeof getTooltipOptions> }
    node: ReactNode
}

/**
 * Tooltip hook. Cartesian chart types use the default renderer (header
 * + one row per visible dataset). Non-cartesian chart types must supply
 * a `render` callback — TypeScript enforces this via the two overloads.
 */
export function useChartTooltip<TType extends CartesianChartType>(args: {
    theme: ChartTheme
    valueFormatter?: (v: number) => string
    formatTitle?: (rawX: unknown) => string
    /** Caption rows appended under the series items on every tooltip. */
    extraLines?: string[]
}): UseChartTooltipReturn
export function useChartTooltip<TType extends ChartType>(args: {
    theme: ChartTheme
    valueFormatter?: (v: number) => string
    formatTitle?: (rawX: unknown) => string
    render: (tooltip: TooltipModel<TType>) => ReactNode
}): UseChartTooltipReturn
export function useChartTooltip<TType extends ChartType>({
    theme,
    valueFormatter,
    formatTitle,
    render,
    extraLines,
}: {
    theme: ChartTheme
    valueFormatter?: (v: number) => string
    formatTitle?: (rawX: unknown) => string
    render?: (tooltip: TooltipModel<TType>) => ReactNode
    extraLines?: string[]
}): UseChartTooltipReturn {
    const [hoverState, setHoverState] = useState<HoverState>(null)
    const [content, setContent] = useState<ReactNode>(null)

    const defaultRender = useCallback(
        (t: TooltipModel<TType>): ReactNode => {
            // The overloads enforce that this branch is only reached when
            // TType extends CartesianChartType. The cast is the bridge
            // between the implementation's wider signature and that
            // overload-enforced invariant.
            return defaultTooltip(
                mapTooltipModelToCtx(
                    t as TooltipModel<CartesianChartType>,
                    theme,
                    valueFormatter
                ),
                extraLines
            )
        },
        [theme, valueFormatter, extraLines]
    )
    const activeRender = render ?? defaultRender

    const onExternal = useCallback(
        (context: { chart: ChartJS; tooltip: TooltipModel<TType> }): void => {
            const t = context.tooltip
            if (t.opacity === 0 || t.dataPoints.length === 0) {
                setHoverState(null)
                return
            }
            const rect = context.chart.canvas.getBoundingClientRect()
            setContent(activeRender(t))
            const first = t.dataPoints[0]
            // chart.lastEvent carries the real mouse position in canvas
            // coordinates. caretX/caretY is the arc centroid for doughnut
            // charts, which places the tooltip near the chart center.
            const lastEvent = (
                context.chart as unknown as {
                    lastEvent?: { x: number | null; y: number | null } | null
                }
            ).lastEvent
            const x = lastEvent?.x ?? t.caretX
            const y = lastEvent?.y ?? t.caretY
            setHoverState({
                dataIndex: first.dataIndex,
                datasetIndex: first.datasetIndex,
                clientX: rect.left + x,
                clientY: rect.top + y,
            })
        },
        [activeRender]
    )

    const plugin = useMemo(() => {
        // A custom renderer manages its own header formatting; skip the
        // title callback so Chart.js doesn't run it on a data shape it
        // doesn't fit (e.g. boxplot's `parsed` is a stats object).
        return {
            tooltip: getTooltipOptions<TType>({
                onExternal,
                formatTitle: render ? undefined : formatTitle,
            }),
        }
    }, [onExternal, formatTitle, render])

    return {
        plugin,
        node: <ChartTooltip hoverState={hoverState}>{content}</ChartTooltip>,
    }
}

function TooltipRow({ item }: { item: TooltipItem }): ReactNode {
    return (
        <div nve-layout="row gap:xxs">
            <div
                style={{
                    display: 'inline-block',
                    width: 12,
                    height: 12,
                    borderRadius: 2,
                    backgroundColor: item.color,
                }}
            />
            <span nve-text="body sm medium">
                {item.label}: <strong>{item.formattedValue}</strong>
                {item.percentage ? ` (${item.percentage})` : null}
            </span>
        </div>
    )
}

function defaultTooltip(ctx: TooltipCtx, extraLines?: string[]): ReactNode {
    if (ctx.items.length === 0) return null
    return (
        <div nve-layout="column gap:xs">
            {ctx.header ? (
                <span nve-text="body sm medium">{ctx.header}</span>
            ) : null}
            {ctx.items.map((item, i) => (
                <TooltipRow key={`${item.label}-${i}`} item={item} />
            ))}
            {(extraLines ?? []).map((line, i) => (
                <span key={`extra-${i}`} nve-text="body sm">
                    {line}
                </span>
            ))}
        </div>
    )
}
