// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
