// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Type definition for environment
interface Environment {
    Name: string
    URL: string
    Color: string
    Description: string
}

// environment-switcher component
class EnvironmentSwitcher extends HTMLElement {
    private _environments: Environment[] = []
    private _currentEnv: Environment | null = null
    private _rendered = false

    static get observedAttributes(): string[] {
        return ['environments']
    }

    connectedCallback(): void {
        if (!this._rendered) {
            this.style.position = 'relative'
            this.parseEnvironments()
            this.render()
            this._rendered = true
        }
    }

    attributeChangedCallback(
        name: string,
        oldValue: string | null,
        newValue: string | null
    ): void {
        if (name === 'environments' && oldValue !== newValue) {
            this.parseEnvironments()
            this.render()
        }
    }

    private parseEnvironments(): void {
        const envAttr = this.getAttribute('environments')
        if (envAttr) {
            try {
                this._environments = JSON.parse(envAttr)
                this._currentEnv = this.findCurrentEnvironment()
            } catch (e) {
                console.error('Failed to parse environments:', e)
                this._environments = []
            }
        }
    }

    private findCurrentEnvironment(): Environment | null {
        const currentOrigin = window.location.origin

        // Try to find an environment that matches the current origin
        const matchedEnv = this._environments.find((env) => {
            try {
                const envUrl = new URL(env.URL)
                return currentOrigin === envUrl.origin
            } catch {
                // If URL parsing fails, try simple string comparison
                return (
                    currentOrigin.startsWith(env.URL) ||
                    env.URL.startsWith(currentOrigin)
                )
            }
        })

        return matchedEnv || this._environments[0] || null
    }

    private render(): void {
        // Hide if no environments configured
        if (this._environments.length === 0) {
            this.style.display = 'none'
            return
        }

        this.style.display = 'block'
        const dropdownId = 'env-switcher-dropdown'

        const currentName = this._currentEnv?.Name || 'Unknown'
        const currentColor = this._currentEnv?.Color || '#888888'

        this.innerHTML = `
            <nve-button
                popovertarget="${dropdownId}"
                container="flat"
                aria-label="Switch environment"
            >
                <span style="display: inline-flex; align-items: center; gap: 6px;">
                    <span
                        style="width: 8px; height: 8px; border-radius: 50%; background-color: ${this.escapeHtml(currentColor)}; flex-shrink: 0;"
                        title="Current environment"
                    ></span>
                    <span>${this.escapeHtml(currentName)}</span>
                </span>
                <nve-icon name="caret" direction="down" size="sm"></nve-icon>
            </nve-button>
            <nve-dropdown id="${dropdownId}">
                <nve-menu style="--min-width: 220px;">
                    ${this._environments
                        .map((env) => {
                            return this.renderMenuItem(env)
                        })
                        .join('')}
                </nve-menu>
            </nve-dropdown>
        `

        this.setupEventListeners()
    }

    private renderMenuItem(env: Environment): string {
        const isCurrent = env.URL === this._currentEnv?.URL
        return `
            <nve-menu-item
                data-url="${this.escapeHtml(env.URL)}"
                ${isCurrent ? 'selected' : ''}
            >
                <span style="display: flex; align-items: flex-start; gap: 8px; width: 100%;">
                    <span
                        style="width: 8px; height: 8px; border-radius: 50%; background-color: ${this.escapeHtml(env.Color)}; flex-shrink: 0; margin-top: 4px;"
                    ></span>
                    <span style="flex: 1; display: flex; flex-direction: column; gap: 2px;">
                        <span style="display: flex; align-items: center; justify-content: space-between;">
                            <span>${this.escapeHtml(env.Name)}</span>
                            ${isCurrent ? '<nve-icon name="check" size="sm"></nve-icon>' : ''}
                        </span>
                        ${env.Description ? `<span style="font-size: 0.75rem; opacity: 0.7;">${this.escapeHtml(env.Description)}</span>` : ''}
                    </span>
                </span>
            </nve-menu-item>
        `
    }

    private setupEventListeners(): void {
        const menuItems = this.querySelectorAll('nve-menu-item[data-url]')
        menuItems.forEach((item) => {
            item.addEventListener('click', () => {
                const url = item.getAttribute('data-url')
                if (url && url !== this._currentEnv?.URL) {
                    // Navigate to the new environment, preserving the current path
                    const currentPath =
                        window.location.pathname + window.location.search
                    window.location.href = url + currentPath
                }
            })
        })
    }

    private escapeHtml(str: string): string {
        const div = document.createElement('div')
        div.textContent = str
        return div.innerHTML
    }
}

export default function () {
    customElements.define('environment-switcher', EnvironmentSwitcher)
}
