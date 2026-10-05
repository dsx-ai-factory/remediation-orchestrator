// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// maestro-clamp: a light-DOM web component that clamps content height
// with a gradient fade and a "Show More" / "Show Less" toggle button.
// If the content fits within the clamp height, the button is hidden.
//
// ONLY USE THIS COMPONENT IF THE CONTENT IS ALREADY WITHIN A SCROLLABLE ELEMENT!
// This will prevent janky nested scrollbars. Otherwise, prefer using actual scroll behavior
//
// Attributes:
//   max-height  – clamped height in px (default: 320)

import styles from './maestro_clamp.css?inline'

const STYLE_ID = 'maestro-clamp-styles'

class MaestroClamp extends HTMLElement {
    private _body!: HTMLDivElement
    private _toggle!: HTMLDivElement
    private _btn!: HTMLElement
    private _expanded = false
    private _maxHeight = 320
    private _observer: ResizeObserver | null = null
    private _initialized = false

    connectedCallback(): void {
        if (!document.getElementById(STYLE_ID)) {
            const el = document.createElement('style')
            el.id = STYLE_ID
            el.textContent = styles
            document.head.appendChild(el)
        }

        if (this._initialized) {
            // Re-attached to DOM; just restart the observer
            if (this._body) {
                this._observer = new ResizeObserver(() => this._checkOverflow())
                this._observer.observe(this._body)
            }
            return
        }
        this._initialized = true

        const attr = this.getAttribute('max-height')
        if (attr) this._maxHeight = parseInt(attr, 10) || 320

        // Wrap existing children
        this._body = document.createElement('div')
        this._body.className = 'maestro-clamp-body'
        this._body.style.maxHeight = `${this._maxHeight}px`
        while (this.firstChild) {
            this._body.appendChild(this.firstChild)
        }

        this._toggle = document.createElement('div')
        this._toggle.className = 'maestro-clamp-toggle'
        this._btn = document.createElement('nve-button')
        this._btn.setAttribute('container', 'flat')
        this._btn.setAttribute('size', 'sm')
        this._btn.textContent = 'Show More'
        this._btn.addEventListener('click', () => this._onToggle())
        this._toggle.appendChild(this._btn)

        this.appendChild(this._body)
        this.appendChild(this._toggle)

        this._observer = new ResizeObserver(() => this._checkOverflow())
        this._observer.observe(this._body)
        requestAnimationFrame(() => this._checkOverflow())
    }

    disconnectedCallback(): void {
        this._observer?.disconnect()
    }

    private _checkOverflow(): void {
        const overflows = this._body.scrollHeight > this._maxHeight
        // Stay available while expanded even if the content now fits, so the
        // reader always has a way back to the clamped view they started from.
        this._toggle.style.display =
            overflows || this._expanded ? 'flex' : 'none'
        this._body.classList.toggle('is-faded', overflows && !this._expanded)
    }

    private _onToggle(): void {
        this._expanded = !this._expanded
        if (this._expanded) {
            this._body.style.maxHeight = `${this._body.scrollHeight}px`
            this._toggle.style.marginTop = '16px'
            this._btn.textContent = 'Show Less'
        } else {
            this._body.style.maxHeight = `${this._maxHeight}px`
            this._toggle.style.marginTop = ''
            this._btn.textContent = 'Show More'
        }
        // Collapsing content that has since shrunk to fit leaves the body's
        // rendered height unchanged, so the ResizeObserver never fires. Without
        // this call the fade and the button would both stay stuck on.
        this._checkOverflow()
    }
}

export default function registerMaestroClamp(): void {
    if (!customElements.get('maestro-clamp')) {
        customElements.define('maestro-clamp', MaestroClamp)
    }
}
