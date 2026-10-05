// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import '@nvidia-elements/core/polyfills'

// Firefox compatibility fix for CSS Anchor Positioning
// The @nvidia-elements/core popover polyfill expects anchorName to be a string, not undefined
// Firefox doesn't support CSS anchor positioning yet, so we add a fallback
;(function () {
    // Only apply if anchorName is not already supported
    if (!('anchorName' in CSSStyleDeclaration.prototype)) {
        Object.defineProperty(CSSStyleDeclaration.prototype, 'anchorName', {
            get: function () {
                // Return empty string instead of undefined to prevent split() errors
                return this.getPropertyValue('anchor-name') || ''
            },
            set: function (value) {
                this.setProperty('anchor-name', value)
            },
            enumerable: true,
            configurable: true,
        })
    }
})()
