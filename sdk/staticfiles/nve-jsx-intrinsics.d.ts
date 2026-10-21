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
 * Merges NV Elements custom element tags into React's JSX.IntrinsicElements,
 * sourced from the type declarations each package generates from its Custom Elements Manifest.
 */
import type { CustomElements as NveElements } from '@nvidia-elements/core/custom-elements-jsx'
import type { CustomElements as NveCodeElements } from '@nvidia-elements/code/custom-elements-jsx'

declare module 'react' {
    // Layout/typography utility attributes from @nvidia-elements/styles — applied to native HTML elements, not nve-* tags.
    interface HTMLAttributes<T> {
        'nve-layout'?: string
        'nve-text'?: string
        'nve-display'?: string
    }

    namespace JSX {
        interface IntrinsicElements extends NveElements, NveCodeElements {}
    }
}

export {}
