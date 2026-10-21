// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { useSyncExternalStore } from 'react'
import { BRAND_COLOR_VARS, DEFAULT_FONT_FAMILY } from './chart-config'

export type ChartTheme = {
    textColor: string
    borderColor: string
    trendNegativeColor: string
    fontFamily: string
    brandColors: readonly string[]
    timezone: string
    crosshairColor: string
    dotBorderColor: string
    referenceBandColor: string
}

function readCssVar(name: string, fallback: string): string {
    const value = getComputedStyle(document.documentElement)
        .getPropertyValue(name)
        .trim()
    return value || fallback
}

function readBrandColors(): string[] {
    const style = getComputedStyle(document.documentElement)
    return BRAND_COLOR_VARS.map(function resolveBrandColor(varName) {
        return style.getPropertyValue(varName).trim()
    })
}

function readTimezone(): string {
    try {
        const tz =
            localStorage.getItem('user-timezone') ||
            Intl.DateTimeFormat().resolvedOptions().timeZone
        Intl.DateTimeFormat(undefined, { timeZone: tz })
        return tz
    } catch {
        return 'UTC'
    }
}

function readTheme(): ChartTheme {
    return {
        textColor: readCssVar('--nve-sys-text-color', '#000'),
        borderColor: readCssVar(
            '--nve-ref-border-color-muted',
            'rgba(0,0,0,0.12)'
        ),
        trendNegativeColor: readCssVar(
            '--nve-sys-visualization-trend-negative-emphasis-color',
            '#d32f2f'
        ),
        fontFamily: DEFAULT_FONT_FAMILY,
        brandColors: readBrandColors(),
        timezone: readTimezone(),
        crosshairColor: readCssVar(
            '--nve-sys-text-muted-color',
            'rgba(128,128,128,0.5)'
        ),
        dotBorderColor: readCssVar(
            '--nve-sys-layer-container-background',
            '#fff'
        ),
        referenceBandColor: readCssVar(
            '--nve-sys-support-warning-emphasis-color',
            '#f59e0b'
        ),
    }
}

// Module-level singleton subscription: one pair of window listeners is
// shared across every component that calls useChartTheme. `cachedTheme` is
// rebuilt only when a theme event fires, which gives useSyncExternalStore
// the referential stability it requires between renders.
//
// Caveat: the window.addEventListener calls run at import time. This is
// safe because Remediation Orchestrator's bundle is parsed exclusively by a browser (no
// SSR, no Node test runtime). If either ever changes, move these inside
// `subscribe` behind a first-call guard.
let cachedTheme: ChartTheme = readTheme()
const listeners = new Set<() => void>()

function onThemeEvent(): void {
    cachedTheme = readTheme()
    listeners.forEach(function notify(cb) {
        cb()
    })
}
window.addEventListener('theme-changed', onThemeEvent)
window.addEventListener('timezone-changed', onThemeEvent)

function subscribe(cb: () => void): () => void {
    listeners.add(cb)
    return function unsubscribe(): void {
        listeners.delete(cb)
    }
}

function getSnapshot(): ChartTheme {
    return cachedTheme
}

/**
 * Returns an NVE-themed chart configuration that re-reads CSS custom
 * properties whenever a `theme-changed` or `timezone-changed` window event
 * fires. The returned object is referentially stable between events so
 * downstream memos do not re-compute on unrelated renders.
 */
export function useChartTheme(): ChartTheme {
    return useSyncExternalStore(subscribe, getSnapshot)
}
