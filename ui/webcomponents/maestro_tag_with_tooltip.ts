// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// MaestroTagWithTooltip - Base class for tag components with optional tooltips

import type { ElementsTagColor } from './types'

const SHARED_TOOLTIP_ID = 'maestro-tag-with-tooltip-shared-tooltip'

export class MaestroTagWithTooltip extends HTMLElement {
    protected _color: ElementsTagColor = 'gray-slate'
    protected _label = 'UNKNOWN'
    protected _size: 'xs' | 'sm' | 'md' = 'sm'
    protected _readonly = false
    protected _tooltipContent: string | null = null
    protected _useSharedTooltip = true
    protected _contentId = `maestro-tag-content-${Math.random().toString(36).substring(2, 11)}`

    connectedCallback(): void {
        if (this.style.display !== 'none') {
            this.style.display = 'inline-flex'
        }
        this.style.verticalAlign = 'middle'
        const sizeAttr = this.getAttribute('size')
        if (sizeAttr === 'xs' || sizeAttr === 'sm' || sizeAttr === 'md') {
            this._size = sizeAttr
        }
        this._readonly = this.hasAttribute('readonly')
        if (!this._readonly && this._useSharedTooltip) {
            window.maestro.useSharedTooltip({
                id: SHARED_TOOLTIP_ID,
                style: '--width: 250px;',
            })
        }
        this.render()
    }

    protected render(): void {
        // Size styles using NVE design tokens
        // Default (sm): height 600, font-size 100, padding 0 size-200 (nve-badge defaults)
        let sizeStyles = ''
        if (this._size === 'md') {
            sizeStyles =
                '--font-size: var(--nve-ref-font-size-200); --padding: 0 var(--nve-ref-size-300); --height: var(--nve-ref-size-800);'
        } else if (this._size === 'xs') {
            sizeStyles =
                '--font-size: var(--nve-ref-font-size-50); --padding: 0 var(--nve-ref-size-100); --height: var(--nve-ref-size-400);'
        }
        const tagStyle = `--font-weight: 600; ${sizeStyles}`

        // If readonly, skip tooltip setup entirely
        if (this._readonly) {
            this.innerHTML = `
                <nve-badge color="${this._color}" style="${tagStyle}">
                    ${this._label}
                </nve-badge>
            `
            return
        }

        const hasTooltip =
            this._useSharedTooltip &&
            this._tooltipContent &&
            document.getElementById(SHARED_TOOLTIP_ID)

        const badgeAttrs = hasTooltip
            ? `interestfor="${SHARED_TOOLTIP_ID}" data-tooltip-content-id="${this._contentId}"`
            : ''

        const hiddenContentHtml = hasTooltip
            ? `<div id="${this._contentId}" style="display: none;">${this._tooltipContent}</div>`
            : ''

        const cursorStyle = hasTooltip ? ' cursor: help;' : ''

        this.innerHTML = `
            ${hiddenContentHtml}<nve-badge color="${this._color}" ${badgeAttrs} style="${tagStyle}${cursorStyle}">
                ${this._label}
            </nve-badge>
        `
    }
}
