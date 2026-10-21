// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// MaestroTagWithTooltip - Base class for tag components with optional tooltips

import { useStyles } from '@nvidia-elements/core/internal'
import { Tag as NVETag } from '@nvidia-elements/core/tag'
import styles from './maestro_tag.css?inline'

export class MaestroTag extends NVETag {
    static override styles = useStyles([...NVETag.styles, styles])
}
