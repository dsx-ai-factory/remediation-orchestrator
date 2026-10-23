// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// maestro-slurm-scontrol-state-tag component
// Displays Slurm scontrol states and flags with appropriate colors and tooltip descriptions

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'
import { getSlurmStateConfig } from './slurm_constants'

class MaestroSlurmScontrolStateTag extends MaestroTagWithTooltip {
    override connectedCallback(): void {
        const value = (this.getAttribute('state') || '').toUpperCase().trim()
        const config = getSlurmStateConfig(value)
        this._color = config.color
        this._label = config.label
        const typeLabel = config.type === 'state' ? 'State' : 'Flag'
        this._tooltipContent = `<span nve-layout="row gap:xs"><strong>${typeLabel}:</strong> ${config.description}</span>`
        super.connectedCallback()
    }
}

// Register the custom element
export default function registerMaestroSlurmScontrolStateTag(): void {
    if (!customElements.get('maestro-slurm-scontrol-state-tag')) {
        customElements.define(
            'maestro-slurm-scontrol-state-tag',
            MaestroSlurmScontrolStateTag
        )
    }
}
