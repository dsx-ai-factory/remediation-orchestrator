// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { useStyles } from '@nvidia-elements/core/internal'
import { Range as NVERange } from '@nvidia-elements/core/range'
import styles from './maestro_range.css?inline'

export class MaestroRange extends NVERange {
    static override styles = useStyles([...NVERange.styles, styles])
}
