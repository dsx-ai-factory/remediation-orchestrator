// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * Merges repo-local custom element tags (defined under ui/webcomponents/)
 * into React's JSX.IntrinsicElements.
 *
 * Vendor (NVE) custom elements are declared in nve-jsx-intrinsics.d.ts; this file
 * covers elements authored in-repo. TypeScript declaration-merges both.
 */
import type { DetailedHTMLProps, HTMLAttributes } from 'react'

export type TimeRangeChangeDetail = {
    type: 'quick' | 'custom'
    value: string | null
    from: string
    to: string
}

type TimeRangePickerAttributes = DetailedHTMLProps<
    HTMLAttributes<HTMLElement> & {
        'quick-filters'?: string
        value?: string
        from?: string
        to?: string
        onchange?: (event: CustomEvent<TimeRangeChangeDetail>) => void
    },
    HTMLElement
>

declare module 'react' {
    namespace JSX {
        interface IntrinsicElements {
            'time-range-picker': TimeRangePickerAttributes
        }
    }
}

export {}
