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
    useEffect,
    useId,
    useRef,
    type CSSProperties,
    type ReactNode,
} from 'react'
import { createPortal } from 'react-dom'
import type { Tooltip as NveTooltipElement } from '@nvidia-elements/core/tooltip'

export type HoverState = {
    dataIndex: number
    datasetIndex: number
    /** Viewport-space x for the tooltip anchor base; anchorOffset is applied by ChartTooltip. */
    clientX: number
    /** Viewport-space y for the tooltip anchor base; anchorOffset is applied by ChartTooltip. */
    clientY: number
} | null

const DEFAULT_ANCHOR_OFFSET = { x: 12, y: 0 }

type ChartTooltipProps = {
    hoverState: HoverState
    children: ReactNode
    position?: 'top' | 'right' | 'bottom' | 'left'
    alignment?: 'start' | 'center' | 'end'
    anchorOffset?: { x: number; y: number }
    'data-testid'?: string
}

/**
 * Portals an `nve-tooltip` to `document.body` and anchors it to a fixed-
 * position `<div>` placed at the hover anchor. The tooltip lives outside the
 * chart's DOM tree — callers don't need a wrapper for positioning context.
 */
export function ChartTooltip({
    hoverState,
    children,
    position = 'right',
    alignment = 'start',
    anchorOffset = DEFAULT_ANCHOR_OFFSET,
    'data-testid': testId,
}: ChartTooltipProps) {
    const anchorId = useId()
    const tooltipRef = useRef<NveTooltipElement | null>(null)
    const isVisible = hoverState !== null

    // Cache the last cursor position so the anchor keeps a layout box while
    // the popover plays its hide animation. Without this, the anchor flips
    // to display:none on hover-out and the still-visible popover briefly
    // snaps to the viewport origin before fading.
    const lastPosRef = useRef<{ clientX: number; clientY: number } | null>(null)
    if (hoverState) {
        lastPosRef.current = {
            clientX: hoverState.clientX,
            clientY: hoverState.clientY,
        }
    }
    const lastPos = lastPosRef.current

    useEffect(() => {
        const tooltip = tooltipRef.current
        if (!tooltip) return
        // `popover` is a global HTML attribute; the nve-tooltip JSX type
        // doesn't surface it, so set it on the element directly before any
        // showPopover() call.
        if (tooltip.getAttribute('popover') !== 'manual') {
            tooltip.setAttribute('popover', 'manual')
        }
        if (isVisible) {
            if (!tooltip.matches(':popover-open')) tooltip.showPopover()
        } else {
            if (tooltip.matches(':popover-open')) tooltip.hidePopover()
        }
    }, [isVisible])

    const anchorStyle: CSSProperties = lastPos
        ? {
              position: 'fixed',
              left: lastPos.clientX + anchorOffset.x,
              top: lastPos.clientY + anchorOffset.y,
              width: 1,
              height: 1,
              opacity: 0,
              pointerEvents: 'none',
              border: 0,
              padding: 0,
          }
        : { display: 'none' }

    return createPortal(
        <>
            <div id={anchorId} style={anchorStyle} />
            <nve-tooltip
                ref={tooltipRef}
                anchor={anchorId}
                position={position}
                alignment={alignment}
                style={{ pointerEvents: 'none', maxWidth: '240px' }}
                data-testid={testId}
            >
                {children}
            </nve-tooltip>
        </>,
        document.body
    )
}
