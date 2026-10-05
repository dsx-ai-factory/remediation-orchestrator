// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useState, useEffect } from 'react'

type ThemeScheme = 'auto' | 'light' | 'dark' | 'high-contrast'
type ResolvedTheme = 'light' | 'dark' | 'high-contrast'

const COOKIE = 'nveTheme'

const THEME_OPTIONS: { label: string; value: ThemeScheme }[] = [
    { label: 'Auto (System)', value: 'auto' },
    { label: 'Light', value: 'light' },
    { label: 'Dark', value: 'dark' },
    { label: 'High Contrast (beta)', value: 'high-contrast' },
]

function getCookie(name: string): string | null {
    const raw = document.cookie.split('; ').find(function (r) {
        return r.startsWith(`${name}=`)
    })
    return raw ? raw.split('=')[1] : null
}

function setCookie(name: string, value: string) {
    const expires = new Date()
    expires.setTime(expires.getTime() + 365 * 24 * 60 * 60 * 1000)
    const secure = window.location.protocol === 'https:' ? ';Secure' : ''
    document.cookie = `${name}=${value};expires=${expires.toUTCString()};path=/;SameSite=Lax${secure}`
}

function resolveScheme(scheme: ThemeScheme): ResolvedTheme {
    if (scheme !== 'auto') return scheme
    return window.matchMedia('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
}

function toNveTheme(resolved: ResolvedTheme): string {
    if (resolved === 'high-contrast') return 'high-contrast nvidia-sans'
    if (resolved === 'dark') return 'dark nvidia-sans'
    return 'light nvidia-sans'
}

function applyTheme(scheme: ThemeScheme) {
    document.documentElement.setAttribute(
        'nve-theme',
        toNveTheme(resolveScheme(scheme))
    )
}

function iconForScheme(scheme: ThemeScheme): 'moon' | 'eye' | 'sun' {
    const resolved = resolveScheme(scheme)
    if (resolved === 'dark') return 'moon'
    if (resolved === 'high-contrast') return 'eye'
    return 'sun'
}

export default function ThemeSwitcher() {
    const [scheme, setScheme] = useState<ThemeScheme>(function () {
        return (getCookie(COOKIE) as ThemeScheme) ?? 'auto'
    })

    useEffect(
        function () {
            applyTheme(scheme)
        },
        [scheme]
    )

    useEffect(
        function () {
            if (scheme !== 'auto') return
            function onOSChange() {
                applyTheme('auto')
            }
            const mq = window.matchMedia('(prefers-color-scheme: dark)')
            mq.addEventListener('change', onOSChange)
            return function () {
                mq.removeEventListener('change', onOSChange)
            }
        },
        [scheme]
    )

    function handleSetTheme(next: ThemeScheme) {
        setCookie(COOKIE, next)
        setScheme(next)
    }

    return (
        <>
            <nve-icon-button
                id="nve-theme-trigger"
                slot="suffix"
                icon-name={iconForScheme(scheme)}
                container="flat"
                aria-label="Theme"
                popovertarget="nve-theme-menu"
            />
            <nve-dropdown id="nve-theme-menu">
                <nve-menu>
                    {THEME_OPTIONS.map(function renderOption({ label, value }) {
                        return (
                            <nve-menu-item
                                key={value}
                                {...(scheme === value
                                    ? { selected: true }
                                    : {})}
                                onClick={function () {
                                    handleSetTheme(value)
                                }}
                            >
                                {label}
                            </nve-menu-item>
                        )
                    })}
                </nve-menu>
            </nve-dropdown>
        </>
    )
}
