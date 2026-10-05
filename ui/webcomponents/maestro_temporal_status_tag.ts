// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// maestro-temporal-status-tag component
// Displays Temporal workflow statuses with appropriate colors and tooltip descriptions

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'
import type { ElementsTagColor } from './types'

type TemporalStatusConfig = {
    color: ElementsTagColor
    label: string
    description: string
}

class MaestroTemporalStatusTag extends MaestroTagWithTooltip {
    override connectedCallback(): void {
        const value = (this.getAttribute('status') || '').toUpperCase().trim()
        const config = TEMPORAL_STATUS_MAP[value] ?? TEMPORAL_STATUS_DEFAULT
        this._color = config.color
        this._label = config.label
        this._tooltipContent = config.description
        super.connectedCallback()
    }
}

// Register the custom element
export default function registerMaestroTemporalStatusTag(): void {
    if (!customElements.get('maestro-temporal-status-tag')) {
        customElements.define(
            'maestro-temporal-status-tag',
            MaestroTemporalStatusTag
        )
    }
}

// =============================================================================
// Status Configuration
// =============================================================================

const TEMPORAL_STATUS_DEFAULT: TemporalStatusConfig = {
    color: 'gray-slate',
    label: 'UNKNOWN',
    description: 'Unrecognized Temporal workflow status.',
}

const TEMPORAL_STATUS_MAP: Record<string, TemporalStatusConfig> = {
    RUNNING: {
        color: 'blue-cobalt',
        label: 'RUNNING',
        description:
            'The workflow is currently executing and has not yet completed.',
    },
    PENDING: {
        color: 'gray-slate',
        label: 'PENDING',
        description:
            'This step has not started yet, or is waiting for a prior stage to complete.',
    },
    COMPLETED: {
        color: 'green-grass',
        label: 'COMPLETED',
        description: 'The workflow finished successfully without any errors.',
    },
    FAILED: {
        color: 'red-tomato',
        label: 'FAILED',
        description:
            'The workflow encountered an error and could not complete successfully.',
    },
    TERMINATED: {
        color: 'yellow-amber',
        label: 'TERMINATED',
        description:
            'The workflow was forcefully stopped before it could complete.',
    },
    CANCELED: {
        color: 'yellow-amber',
        label: 'CANCELED',
        description:
            'The workflow was canceled, either by user request or programmatically.',
    },
    TIMED_OUT: {
        color: 'orange-pumpkin',
        label: 'TIMED_OUT',
        description:
            'The workflow exceeded its allowed execution time and was stopped.',
    },
    CONTINUED_AS_NEW: {
        color: 'purple-plum',
        label: 'CONTINUED_AS_NEW',
        description:
            'The workflow completed and started a new execution with a fresh history.',
    },
    EXPIRED: {
        color: 'purple-plum',
        label: 'EXPIRED',
        description:
            'The workflow execution has expired and is no longer available.',
    },
    INDEXING_SKIPPED: {
        color: 'gray-slate',
        label: 'INDEXING_SKIPPED',
        description:
            'This workflow run was configured to skip automatic indexing.',
    },
}
