// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useStyles } from '@nvidia-elements/core/internal'
import { Range as NVERange } from '@nvidia-elements/core/range'
import styles from './maestro_range.css?inline'

export class MaestroRange extends NVERange {
    static override styles = useStyles([...NVERange.styles, styles])
}
