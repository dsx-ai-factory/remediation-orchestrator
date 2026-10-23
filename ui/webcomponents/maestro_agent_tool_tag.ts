// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// MaestroAgentToolTag - Displays agent tool names with optional description tooltips

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'

class MaestroAgentToolTag extends MaestroTagWithTooltip {
    override connectedCallback(): void {
        const name = this.getAttribute('name') || 'UNKNOWN'
        const description = this.getAttribute('description') || null
        const color = this.getAttribute('color') || 'gray-slate'

        this._label = name
        this._color = color as typeof this._color
        const tooltip = document.createElement('span')
        tooltip.textContent = description
        this._tooltipContent = description ? tooltip.outerHTML : null
        this._size = 'sm'

        super.connectedCallback()
    }
}

// Register the custom element
export default function registerMaestroAgentToolTag(): void {
    if (!customElements.get('maestro-agent-tool-tag')) {
        customElements.define('maestro-agent-tool-tag', MaestroAgentToolTag)
    }
}
