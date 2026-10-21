// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

class MaestroEmptyState extends HTMLElement {
    static get observedAttributes(): string[] {
        return ['icon-name', 'heading', 'description']
    }

    connectedCallback(): void {
        this.render()
    }

    attributeChangedCallback(): void {
        this.render()
    }

    private render(): void {
        const iconName = this.getAttribute('icon-name') || 'placeholder'
        const heading = this.getAttribute('heading') || ''
        const description = this.getAttribute('description') || ''

        this.setAttribute('nve-layout', 'column gap:sm pad:xl align:center')
        this.setAttribute('nve-text', 'body muted')
        this.style.justifyContent = 'center'
        this.style.height = '100%'

        this.innerHTML = ''

        const icon = document.createElement('nve-icon')
        icon.setAttribute('name', iconName)
        icon.setAttribute(
            'style',
            '--width: 48px; --height: 48px; opacity: 0.5'
        )
        this.appendChild(icon)

        const h2 = document.createElement('h2')
        h2.setAttribute('nve-text', 'heading md')
        h2.textContent = heading
        this.appendChild(h2)

        if (description) {
            const p = document.createElement('p')
            p.setAttribute('nve-text', 'body muted')
            p.setAttribute('style', 'text-align: center; max-width: 400px')
            p.textContent = description
            this.appendChild(p)
        }
    }
}

export { MaestroEmptyState }
