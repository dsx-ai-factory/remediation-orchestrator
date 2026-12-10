// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { CustomElements } from '@nvidia-elements/core/custom-elements-jsx'
import type { TimeRangePickerAttributes } from './webcomponents-jsx'

declare module 'react' {
    interface HTMLAttributes<T> {
        'nve-layout'?: string
        'nve-text'?: string
        'nve-display'?: string
    }
    namespace JSX {
        interface IntrinsicElements extends CustomElements {
            'time-range-picker': TimeRangePickerAttributes
        }
    }
}

export {}
