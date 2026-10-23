// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// MaestroTagWithTooltip - Base class for tag components with optional tooltips

import { useStyles } from '@nvidia-elements/core/internal'
import { Tag as NVETag } from '@nvidia-elements/core/tag'
import styles from './maestro_tag.css?inline'

export class MaestroTag extends NVETag {
    static override styles = useStyles([...NVETag.styles, styles])
}
