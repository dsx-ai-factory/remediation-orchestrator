// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// rack-heatmap component
// Displays a compact inline heatmap of rack nodes as colored squares.
// Click navigates to node detail page, hover shows shared tooltip with node info.

import { getSlurmStateColor } from './slurm_constants'

type RackNodeData = {
    nodeId: string
    state: string
    tooltipId: string
}

const NODE_SIZE = 14
const NODE_GAP = 4

class RackHeatmap extends HTMLElement {
    private _nodes: RackNodeData[] = []
    private _rendered = false

    connectedCallback(): void {
        if (!this._rendered) {
            this.style.cssText = 'display: inline-block; position: relative;'
            this.collectNodes()
            this.render()
            this._rendered = true
        }
    }

    private collectNodes(): void {
        const nodeElements = this.querySelectorAll('rack-node')
        this._nodes = Array.from(nodeElements).map((el) => {
            return {
                nodeId: el.getAttribute('node-id') || '',
                state: (el.getAttribute('state') || '').toUpperCase(),
                tooltipId: el.id || '',
            }
        })
    }

    private render(): void {
        // Add hover styles via CSS (more performant than JS hover handlers)
        this.injectStyles()

        const container = document.createElement('div')
        container.className = 'heatmap-container inline-flex items-center'
        container.style.gap = `${NODE_GAP}px`
        container.style.height = `${NODE_SIZE + 4}px`

        if (this._nodes.length === 0) {
            const emptySpan = document.createElement('span')
            emptySpan.className = 'text-[10px]'
            emptySpan.style.color = 'var(--nve-sys-text-muted-color)'
            emptySpan.textContent = 'No nodes'
            container.appendChild(emptySpan)
            this.appendChild(container)
            return
        }

        this._nodes.forEach((node) => {
            container.appendChild(this.createNodeCell(node))
        })

        this.appendChild(container)
    }

    private createNodeCell(node: RackNodeData): HTMLElement {
        const isEmpty = !node.nodeId || !node.state

        // Empty placeholder - just a div
        if (isEmpty) {
            const cell = document.createElement('div')
            cell.className = 'heatmap-cell'
            cell.style.cssText = `
                width: ${NODE_SIZE}px;
                height: ${NODE_SIZE}px;
                border-radius: 1px;
                background: var(--nve-ref-color-gray-slate-200);
                opacity: 0.4;
            `
            return cell
        }

        // Active node - wrap in anchor for native link behavior
        const link = document.createElement('a')
        link.className = 'heatmap-cell heatmap-cell-active'
        link.href = `/monitor/node?nodeId=${encodeURIComponent(node.nodeId)}`

        // Wire up shared tooltip
        if (node.tooltipId) {
            link.setAttribute('interestfor', 'rack-node-tooltip')
            link.setAttribute('data-tooltip-content-id', node.tooltipId)
        }

        const colorName = getSlurmStateColor(node.state)
        link.style.cssText = `
            display: block;
            width: ${NODE_SIZE}px;
            height: ${NODE_SIZE}px;
            border-radius: 1px;
            background-color: var(--nve-ref-color-${colorName}-600);
        `

        return link
    }

    private injectStyles(): void {
        // Only inject once per document
        if (document.getElementById('rack-heatmap-styles')) return

        const style = document.createElement('style')
        style.id = 'rack-heatmap-styles'
        style.textContent = `
            .heatmap-cell-active {
                transition: transform 0.1s ease, box-shadow 0.1s ease;
            }
            .heatmap-cell-active:hover {
                transform: scale(1.4);
                z-index: 10;
                box-shadow: 0 0 0 2px var(--nve-sys-focus-ring-color);
            }
        `
        document.head.appendChild(style)
    }
}

// rack-node component (data holder for tooltip content, attributes read by parent)
class RackNode extends HTMLElement {}

export default function registerRackHeatmap(): void {
    if (!customElements.get('rack-heatmap')) {
        customElements.define('rack-heatmap', RackHeatmap)
    }
    if (!customElements.get('rack-node')) {
        customElements.define('rack-node', RackNode)
    }
}
