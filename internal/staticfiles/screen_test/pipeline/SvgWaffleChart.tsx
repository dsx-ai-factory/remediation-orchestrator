// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { colors } from './style'

const PADDING = 8
const CELL_SIZE = 8
const CELL_PITCH = CELL_SIZE + 1
const HOVER_STROKE_WIDTH = 2
const HOVER_STROKE_COLOR = 'var(--nve-sys-focus-ring-color, #fff)'

// Badge sits in the gap between the tank top border and the topmost cell row.
// With layout height=130, PADDING=8, CELL_PITCH=9: top cell starts at y+14,
// so a 12px badge at y+1 ends at y+13 — 1px clear of the first cell.
const OVERFLOW_BADGE_HEIGHT = 12
const OVERFLOW_BADGE_WIDTH = 30
const OVERFLOW_BADGE_OFFSET_Y = 1
const OVERFLOW_FONT_SIZE = 11

export type WaffleSegment = {
    count: number
    color: string
    label: string
    hostnames?: string[]
}

export type WaffleTooltipState = {
    clientX: number
    clientY: number
    color: string
    hostname: string
}

type SvgWaffleChartProps = {
    x: number
    y: number
    width: number
    height: number
    // Segments in bottom-up render order. Later segments (top of stack) are
    // preserved first when clipping — give higher-priority statuses higher indexes.
    segments: WaffleSegment[]
    cellHrefFromHostname?: (hostname: string) => string
    onCellHover?: (state: WaffleTooltipState | null) => void
}

// When total > maxCells, clips from index 0 (bottom) first to keep
// high-priority segments (top of stack) visible.
function clipSegments(segments: WaffleSegment[], maxCells: number): number[] {
    const total = segments.reduce(function sum(acc, s) {
        return acc + s.count
    }, 0)
    if (total <= maxCells) {
        return segments.map(function getCount(s) {
            return s.count
        })
    }
    const counts = segments.map(function getCount(s) {
        return s.count
    })
    let remaining = maxCells
    for (let i = counts.length - 1; i >= 0; i--) {
        counts[i] = Math.min(counts[i], remaining)
        remaining -= counts[i]
    }
    return counts
}

export function SvgWaffleChart({
    x,
    y,
    width,
    height,
    segments,
    cellHrefFromHostname,
    onCellHover,
}: SvgWaffleChartProps) {
    const colCount = Math.floor((width - PADDING * 2) / CELL_PITCH)
    const maxCells = colCount * Math.floor((height - PADDING * 2) / CELL_PITCH)

    const visibleCounts = clipSegments(segments, maxCells)
    const overflow =
        segments.reduce(function sum(acc, s) {
            return acc + s.count
        }, 0) -
        visibleCounts.reduce(function sum(acc, c) {
            return acc + c
        }, 0)

    const cells: {
        color: string
        label: string
        hostname?: string
        href?: string
    }[] = []
    for (let si = 0; si < segments.length; si++) {
        const seg = segments[si]
        for (let i = 0; i < visibleCounts[si]; i++) {
            const hostname = seg.hostnames?.[i]
            cells.push({
                color: seg.color,
                label: seg.label,
                hostname,
                href: hostname ? cellHrefFromHostname?.(hostname) : undefined,
            })
        }
    }

    return (
        <g>
            <style>
                {`
                .touchless-waffle-cell:hover,
                .touchless-waffle-cell-link:focus .touchless-waffle-cell {
                    stroke: ${HOVER_STROKE_COLOR};
                    stroke-width: ${HOVER_STROKE_WIDTH}px;
                }
                `}
            </style>
            {cells.map(function renderCell(cell, i) {
                const row = Math.floor(i / colCount)
                const col = i % colCount
                const cx = x + PADDING + col * CELL_PITCH
                const cy = y + height - PADDING - (row + 1) * CELL_PITCH
                const rect = (
                    <rect
                        className="touchless-waffle-cell"
                        x={cx}
                        y={cy}
                        width={CELL_SIZE}
                        height={CELL_SIZE}
                        fill={cell.color}
                        stroke="transparent"
                        strokeWidth={0}
                        vectorEffect="non-scaling-stroke"
                        aria-label={cell.href ? undefined : cell.hostname}
                        aria-hidden={cell.href ? true : undefined}
                        onMouseEnter={
                            cell.hostname
                                ? function handleEnter(e: React.MouseEvent) {
                                      if (!onCellHover) {
                                          return
                                      }
                                      const rect =
                                          e.currentTarget.getBoundingClientRect()
                                      onCellHover({
                                          clientX: rect.left + rect.width / 2,
                                          clientY: rect.top,
                                          color: cell.color,
                                          hostname: cell.hostname!,
                                      })
                                  }
                                : undefined
                        }
                        onMouseLeave={
                            cell.hostname
                                ? function handleLeave() {
                                      onCellHover?.(null)
                                  }
                                : undefined
                        }
                    />
                )
                if (!cell.href) {
                    return <g key={i}>{rect}</g>
                }
                return (
                    <a
                        key={i}
                        className="touchless-waffle-cell-link"
                        href={cell.href}
                        aria-label={cell.hostname}
                        style={{ cursor: 'pointer' }}
                    >
                        {rect}
                    </a>
                )
            })}
            {overflow > 0 && (
                <text
                    x={x + width - PADDING - OVERFLOW_BADGE_WIDTH / 2}
                    y={y + OVERFLOW_BADGE_OFFSET_Y + OVERFLOW_BADGE_HEIGHT / 2}
                    textAnchor="middle"
                    dominantBaseline="middle"
                    fontSize={OVERFLOW_FONT_SIZE}
                    fontWeight={700}
                    fill={colors.textMuted}
                >
                    {`+${overflow}`}
                </text>
            )}
        </g>
    )
}
