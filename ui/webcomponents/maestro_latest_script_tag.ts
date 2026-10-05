// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { MaestroTagWithTooltip } from './maestro_tag_with_tooltip'
import type { ElementsTagColor } from './types'

const LATEST_SCRIPT_TAG_TOOLTIP =
    '<div>The most recently updated version for this script. This version will be used as the <strong style="color:var(--green-deployment)">Green Deployment</strong> if a <strong style="color:var(--blue-deployment)">Blue Deployment</strong> is designated.</div>'

class MaestroLatestScriptTag extends MaestroTagWithTooltip {
    protected override _size: 'xs' | 'sm' | 'md' = 'xs'
    protected override _label = 'Latest'
    protected override _color: ElementsTagColor = 'green-grass'
    protected override _tooltipContent: string | null =
        LATEST_SCRIPT_TAG_TOOLTIP
}

export default function registerMaestroLatestScriptTag(): void {
    if (!customElements.get('maestro-latest-script-tag')) {
        customElements.define(
            'maestro-latest-script-tag',
            MaestroLatestScriptTag
        )
    }
}
