// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

export type WaffleNode = {
    /** CSS color value (e.g., "red", "#440000", "var(--nve-sys-status-running-color)") */
    color: string
    /** Lower values appear first */
    sortPriority?: number
    /** Content shown on hover (plain text or HTML - automatically detected) */
    tooltipContent?: string
    /** URL to navigate on click */
    linkHref?: string
}

const CELL_SIZE = '10px'
const CELL_GAP = '1px'
const STYLE_ELEMENT_ID = 'waffle-style'

/**
 * Div-based waffle chart for rendering nodes.
 *
 * 🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇🧇
 *
 * Note: tooltipContent automatically detects HTML (presence of tags) and renders accordingly.
 *       Plain text is safely escaped, HTML is rendered as-is.
 *
 * ## Usage:
 *
 *   You can specify the cell content in a nodes attribute (JSON array of nodes):
 *
 *   ```
 *   <waffle-chart nodes='[{"color":"red","tooltipContent":"node-01"}]'></waffle-chart>
 *   ```
 *
 *   You can alternatively put the same content in a child script element.
 *   This may be preferable for very large datasets, compared with stuffing several thousand nodes into a DOM attribute.
 *   If you choose this method, the child <script> element must have type="application/json".
 *
 *   ```
 *   <waffle-chart>
 *     <script type="application/json">
 *       [
 *         {"color": "var(--nve-sys-status-passed-color)", "tooltipContent": "node-01"},
 *         {"color": "#ff0000", "tooltipContent": "node-02", "linkHref": "/node/02"},
 *         ...
 *       ]
 *     </script>
 *   </waffle-chart>
 *   ```
 *
 * ## JavaScript API
 *   Or you can add nodes to the chart after it's been initialized.
 *   This would be useful for progressively loading content from a streamed source.
 *
 *   ```
 *   <waffle-chart tooltip-id="my-tooltip" cell-size="10px" cell-gap="1px"></waffle-chart>
 *
 *   const waffle = document.querySelector('waffle-chart')
 *   waffle.setExpectedTotal(10000)  // Sizes the chart to its expected total size without needing the actual node data yet.
 *   waffle.addNodes([
 *     { color: 'var(--nve-sys-status-passed-color)', sortPriority: 5, tooltipContent: 'node-01' },
 *     { color: '#ff0000', sortPriority: 1, tooltipContent: '<strong>node-02</strong><br>Status: Failed', linkHref: '/node/02' },
 *   ])
 *
 *   waffle.clear()  // Reset the chart
 *   ```
 *
 */

class WaffleChart extends HTMLElement {
    private static stylesInjected = false
    private container: HTMLDivElement | null = null
    private nodes: WaffleNode[] = []
    private expectedTotal = 0
    private cellSize: string = CELL_SIZE
    private cellGap: string = CELL_GAP

    private injectStyles(cellSize: string, cellGap: string): void {
        // static property; styles are only injected once
        if (WaffleChart.stylesInjected) return
        WaffleChart.stylesInjected = true

        const style = document.createElement('style')
        style.id = STYLE_ELEMENT_ID
        style.textContent = `
            waffle-chart {
                display: block;
                position: relative;
                min-height: 50px;
                contain: content;
            }
            .waffle-container {
                display: flex;
                flex-wrap: wrap;
                align-content: flex-start;
                gap: ${cellGap};
            }
            .waffle-cell {
                box-sizing: border-box;
                border: none;
                padding: 0;
                width: ${cellSize};
                height: ${cellSize};
            }
            .waffle-cell:hover {
                outline: 2px solid var(--nve-sys-focus-ring-color, #fff);
            }
            .waffle-cell-href {
                cursor: pointer;
            }
        `
        document.head.appendChild(style)
    }

    get tooltipId(): string {
        return this.getAttribute('tooltip-id') || 'waffle-tooltip'
    }

    connectedCallback(): void {
        // Read cell size and gap from attributes if provided (accepts any CSS size)
        const cellSizeAttr = this.getAttribute('cell-size')
        if (cellSizeAttr) {
            this.cellSize = cellSizeAttr.trim()
        }

        const cellGapAttr = this.getAttribute('cell-gap')
        if (cellGapAttr) {
            this.cellGap = cellGapAttr.trim()
        }
        this.injectStyles(this.cellSize, this.cellGap)

        this.setupContainer()

        requestAnimationFrame(() => {
            // Load nodes from attribute or script child (for SSR)
            const nodesAttr = this.getAttribute('nodes')
            if (nodesAttr) {
                this.addNodes(this.parseNodesJson(nodesAttr, 'nodes attribute'))
            } else {
                const script = this.querySelector(
                    'script[type="application/json"]'
                )
                if (script?.textContent) {
                    this.addNodes(
                        this.parseNodesJson(script.textContent, 'script child')
                    )
                }
            }
        })
    }

    private setupContainer(): void {
        this.container = document.createElement('div')
        this.container.className = 'waffle-container'
        this.container.style.gap = this.cellGap
        this.appendChild(this.container)

        // Event delegation for mouse events
        this.container.addEventListener(
            'mouseover',
            this.handleMouseOver.bind(this)
        )
        this.container.addEventListener('click', this.handleClick.bind(this))
    }

    /** Set the expected total number of nodes (shows placeholders). */
    setExpectedTotal(total: number): void {
        this.expectedTotal = total
        this.render()
    }

    /** Add nodes to the chart, inserting in sorted order by sortPriority. */
    addNodes(nodes: WaffleNode[]): void {
        for (const node of nodes) {
            this.insertNodeSorted(node)
        }
        this.render()
    }

    private insertNodeSorted(node: WaffleNode): void {
        const priority = node.sortPriority ?? Infinity

        // If no priority was specified, take a shortcut and add the node to the end of the array
        if (priority === Infinity) {
            this.nodes.push(node)
            return
        }

        // Binary search for insertion point
        let left = 0
        let right = this.nodes.length

        while (left < right) {
            const mid = Math.floor((left + right) / 2)
            const midPriority = this.nodes[mid].sortPriority ?? Infinity

            if (midPriority <= priority) {
                left = mid + 1
            } else {
                right = mid
            }
        }

        this.nodes.splice(left, 0, node)
    }

    /** Clear all nodes and reset the chart. */
    clear(): void {
        this.nodes = []
        this.expectedTotal = 0
        this.render()
    }

    /** Get the current number of nodes. */
    get nodeCount(): number {
        return this.nodes.length
    }

    private isValidNode(obj: unknown): obj is WaffleNode {
        if (typeof obj !== 'object' || obj === null) return false
        const node = obj as Record<string, unknown>

        if (typeof node.color !== 'string') return false
        if (
            node.sortPriority !== undefined &&
            typeof node.sortPriority !== 'number'
        )
            return false
        if (
            node.tooltipContent !== undefined &&
            typeof node.tooltipContent !== 'string'
        )
            return false
        if (node.linkHref !== undefined && typeof node.linkHref !== 'string')
            return false

        return true
    }

    private parseNodesJson(json: string, source: string): WaffleNode[] {
        let data: unknown
        try {
            data = JSON.parse(json)
        } catch (e) {
            console.error(`waffle-chart: invalid JSON in ${source}`, e)
            return []
        }

        if (!Array.isArray(data)) {
            console.error(
                `waffle-chart: ${source} must be an array, but was ${typeof data}`
            )
            return []
        }

        return data.filter((node, i) => {
            if (!this.isValidNode(node)) {
                console.warn(
                    `waffle-chart: invalid node at index ${i} in ${source}, skipping`
                )
                return false
            }
            return true
        })
    }

    private createCell(
        color: string,
        index: number,
        isNode: boolean
    ): HTMLButtonElement | HTMLDivElement | HTMLAnchorElement {
        if (isNode) {
            const node = this.nodes[index]
            const cell = document.createElement('button')
            cell.type = 'button'
            cell.className = 'waffle-cell waffle-node'
            cell.style.backgroundColor = color
            if (node.linkHref) {
                cell.className += ' waffle-cell-href'
            }
            cell.dataset.index = String(index)

            if (node.tooltipContent) {
                cell.setAttribute('interestfor', this.tooltipId)
                cell.setAttribute('data-tooltip-content', node.tooltipContent)

                // Mark as HTML tooltip - container created lazily on first hover
                if (this.isHTML(node.tooltipContent)) {
                    cell.setAttribute('data-tooltip-html', '')
                }
            }
            return cell
        } else {
            const cell = document.createElement('div')
            cell.className = 'waffle-cell waffle-placeholder'
            cell.style.backgroundColor = color
            return cell
        }
    }

    private render(): void {
        if (!this.container) return

        this.container.innerHTML = ''

        // Use DocumentFragment for batch insert (ensuring a single reflow at most)
        const fragment = document.createDocumentFragment()

        // Render nodes
        for (let i = 0; i < this.nodes.length; i++) {
            const node = this.nodes[i]
            const cell = this.createCell(node.color, i, true)
            fragment.appendChild(cell)
        }

        // Render placeholders for remaining expected nodes
        const placeholderColor = 'var(--nve-sys-layer-surface-background, #333)'
        for (let i = this.nodes.length; i < this.expectedTotal; i++) {
            const cell = this.createCell(placeholderColor, i, false)
            fragment.appendChild(cell)
        }

        this.container.appendChild(fragment)

        // Notify shared tooltips to rescan for new popovertarget elements
        window.maestro.refreshSharedTooltips()
    }

    private handleMouseOver(event: MouseEvent): void {
        const target = event.target as HTMLElement
        if (!target.classList.contains('waffle-node')) return

        const cell = target
        const index = parseInt(cell.dataset.index || '-1', 10)
        if (index < 0 || index >= this.nodes.length) return

        // Lazily create the hidden tooltip content element on first hover
        // This helps reduce the DOM size and memory footprint for large datasets
        if (
            cell.hasAttribute('data-tooltip-html') &&
            !cell.hasAttribute('data-tooltip-content-id')
        ) {
            const content = cell.getAttribute('data-tooltip-content')
            if (content) {
                const container = document.createElement('div')
                container.id = Math.random().toString(36).substring(2, 10)
                container.innerHTML = content
                container.style.display = 'none'
                cell.setAttribute('data-tooltip-content-id', container.id)
                cell.appendChild(container)
            }
        }
    }

    private handleClick(event: MouseEvent): void {
        const target = event.target as HTMLElement
        if (!target.classList.contains('waffle-node')) return

        const index = parseInt(target.dataset.index || '-1', 10)
        if (index >= 0 && index < this.nodes.length) {
            const node = this.nodes[index]
            if (node.linkHref) {
                // Emulate native anchor click behavior
                if (event.ctrlKey || event.metaKey || event.button === 1) {
                    // Ctrl/Cmd+click or middle click → new tab
                    window.open(
                        window.maestro.navigate(node.linkHref),
                        '_blank'
                    )
                } else if (event.shiftKey) {
                    // Shift+click → new window
                    window.open(window.maestro.navigate(node.linkHref))
                } else {
                    // Normal click → same tab
                    window.location.href = window.maestro.navigate(
                        node.linkHref
                    )
                }
            }
        }
    }

    private isHTML(content: string): boolean {
        // Check if the content contains HTML tags
        return /<[^>]+>/.test(content)
    }
}

export default function registerWaffleDiv(): void {
    if (!customElements.get('waffle-chart')) {
        customElements.define('waffle-chart', WaffleChart)
    }
}
