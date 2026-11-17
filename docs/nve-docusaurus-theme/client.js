// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
