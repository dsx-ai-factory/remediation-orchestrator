// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import './styles.css'

if (typeof window !== 'undefined') {
    function nveThemeValue(theme) {
        if (theme === 'dark') {
            return 'dark nvidia-sans'
        }
        return 'light nvidia-sans'
    }

    function syncNveTheme() {
        const root = document.documentElement
        const docusaurusTheme = root.getAttribute('data-theme')
        root.setAttribute('nve-theme', nveThemeValue(docusaurusTheme))
        root.setAttribute('nve-transition', 'auto')
    }

    syncNveTheme()

    const observer = new MutationObserver(function handleThemeChange(
        mutations
    ) {
        for (const mutation of mutations) {
            if (mutation.attributeName === 'data-theme') {
                syncNveTheme()
                return
            }
        }
    })
    observer.observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['data-theme'],
    })

    import('@nvidia-elements/core/bundles/index.js').catch(
        function handleNveLoadError(err) {
            console.error('Failed to load @nvidia-elements/core:', err)
        }
    )
}
