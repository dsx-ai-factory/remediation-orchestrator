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
 * Contrast-aware environment color system.
 *
 * Derives selection highlight, link hover, and link visited colors from the
 * datacenter's custom env color. Uses WCAG 2 relative luminance and contrast
 * ratio formulas to ensure:
 *   - Selection background is visible against the page background
 *   - Selection text is readable against the selection background
 *   - Link hover/visited colors meet 4.5:1 contrast against the page background
 *
 * Exposes `updateEnvColor` on window so the color picker and theme switcher
 * can trigger recalculation.
 *
 * References:
 *   - WCAG 2 relative luminance & contrast ratio:
 *     https://www.w3.org/TR/WCAG20-TECHS/G18.html
 *   - Lea Verou on OKLCh lightness thresholds for contrast:
 *     https://lea.verou.me/blog/2024/contrast-color/
 *   - Programmatic foreground color adjustment for contrast:
 *     https://www.javaspring.net/blog/calculating-contrasting-colours-in-javascript/
 *   - APCA (Accessible Perceptual Contrast Algorithm) background:
 *     https://git.apcacontrast.com/documentation/APCA_in_a_Nutshell.html
 */

type RGB = [number, number, number]

/** sRGB linearization for a single 0-255 channel. */
function linearize(v: number): number {
    const s = v / 255
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4)
}

/** WCAG 2 relative luminance from 0-255 RGB. */
function luminance(r: number, g: number, b: number): number {
    return 0.2126 * linearize(r) + 0.7152 * linearize(g) + 0.0722 * linearize(b)
}

/** WCAG 2 contrast ratio between two luminance values. */
function contrastRatio(l1: number, l2: number): number {
    const lighter = Math.max(l1, l2)
    const darker = Math.min(l1, l2)
    return (lighter + 0.05) / (darker + 0.05)
}

/** Linear interpolation between two RGB colors. t=0 returns a, t=1 returns b. */
function mixRGB(a: RGB, b: RGB, t: number): RGB {
    return [
        Math.round(a[0] + (b[0] - a[0]) * t),
        Math.round(a[1] + (b[1] - a[1]) * t),
        Math.round(a[2] + (b[2] - a[2]) * t),
    ]
}

function toHex(r: number, g: number, b: number): string {
    return `#${((1 << 24) + (r << 16) + (g << 8) + b).toString(16).slice(1)}`
}

function parseHex(color: string): RGB | null {
    const m = /^#?([a-f\d]{2})([a-f\d]{2})([a-f\d]{2})$/i.exec(color)
    if (!m) return null
    return [parseInt(m[1], 16), parseInt(m[2], 16), parseInt(m[3], 16)]
}

/**
 * Binary-search for the minimum mix factor that brings `rgb` to at least
 * `minRatio` contrast against `pageLum`. Mixes toward white on dark
 * backgrounds, toward black on light backgrounds.
 */
function ensureContrast(
    rgb: RGB,
    minRatio: number,
    pageLum: number,
    isDark: boolean
): RGB {
    if (contrastRatio(luminance(...rgb), pageLum) >= minRatio) return rgb
    const target: RGB = isDark ? [255, 255, 255] : [0, 0, 0]
    let lo = 0
    let hi = 1
    for (let i = 0; i < 16; i++) {
        const mid = (lo + hi) / 2
        const c = mixRGB(rgb, target, mid)
        if (contrastRatio(luminance(...c), pageLum) < minRatio) {
            lo = mid
        } else {
            hi = mid
        }
    }
    return mixRGB(rgb, target, hi)
}

// Approximate page background luminance values
const DARK_PAGE_LUM = luminance(26, 26, 26)
const LIGHT_PAGE_LUM = luminance(255, 255, 255)
const MID_GREY: RGB = [128, 128, 128]

// Minimum contrast ratios
const MIN_BG_CONTRAST = 1.8 // selection bg vs page bg
const MIN_LINK_CONTRAST = 4.5 // link text vs page bg

function isDarkTheme(): boolean {
    return (
        document.documentElement.getAttribute('nve-theme')?.includes('dark') ??
        false
    )
}

export function updateEnvColor(color: string): void {
    const root = document.documentElement

    root.style.setProperty('--env-primary-color', color)

    const rgb = parseHex(color)
    if (!rgb) return

    const [R, G, B] = rgb
    const envLum = luminance(R, G, B)

    const isDark = isDarkTheme()
    const pageLum = isDark ? DARK_PAGE_LUM : LIGHT_PAGE_LUM

    // --- Selection background ---
    // Ensure the selection bg has enough contrast against the page background.
    // For very dark env colors on dark themes (or very light on light themes),
    // mix toward mid-grey until the minimum contrast is reached.
    let bgLum = envLum

    if (contrastRatio(bgLum, pageLum) < MIN_BG_CONTRAST) {
        let lo = 0,
            hi = 1
        for (let i = 0; i < 16; i++) {
            const mid = (lo + hi) / 2
            const c = mixRGB([R, G, B], MID_GREY, mid)
            if (contrastRatio(luminance(...c), pageLum) < MIN_BG_CONTRAST) {
                lo = mid
            } else {
                hi = mid
            }
        }
        const [bgR, bgG, bgB] = mixRGB([R, G, B], MID_GREY, hi)
        bgLum = luminance(bgR, bgG, bgB)
        root.style.setProperty('--env-selection-bg', toHex(bgR, bgG, bgB))
    } else {
        root.style.removeProperty('--env-selection-bg')
    }

    // --- Selection text color ---
    // Pick white or black based on which gives higher contrast against
    // the (possibly adjusted) selection background.
    const whiteCr = contrastRatio(bgLum, 1.0)
    const blackCr = contrastRatio(bgLum, 0.0)
    root.style.setProperty(
        '--env-selection-text',
        whiteCr > blackCr ? 'white' : 'black'
    )

    // --- Link hover & visited colors ---
    // Derive from env color, then ensure minimum 4.5:1 contrast against the
    // page background. If contrast is too low, mix toward white (on dark
    // backgrounds) or black (on light backgrounds) until it passes.
    const hoverBase = mixRGB([R, G, B], [255, 255, 255], 0.2)
    const visitedBase = mixRGB([R, G, B], [128, 0, 128], 0.3)

    const hoverFinal = ensureContrast(
        hoverBase,
        MIN_LINK_CONTRAST,
        pageLum,
        isDark
    )
    const visitedFinal = ensureContrast(
        visitedBase,
        MIN_LINK_CONTRAST,
        pageLum,
        isDark
    )

    root.style.setProperty(
        '--nve-sys-text-link-hover-color',
        toHex(...hoverFinal)
    )
    root.style.setProperty(
        '--nve-sys-text-link-visited-color',
        toHex(...visitedFinal)
    )

    // Update Maestro logo SVG fill colors
    document.querySelectorAll<SVGElement>('.st7, .st8').forEach((el) => {
        el.style.fill = color
    })
}

declare global {
    interface Window {
        updateEnvColor: typeof updateEnvColor
    }
}

/**
 * Initialize env color system. Must be called after the theme has been applied
 * (so nve-theme attribute is set on <html>).
 */
export function initEnvColor(): void {
    // Expose globally for the color picker oninput and inline onclick handlers
    window.updateEnvColor = updateEnvColor

    // Initial calculation
    const color = getComputedStyle(document.documentElement)
        .getPropertyValue('--env-primary-color')
        .trim()
    if (color) updateEnvColor(color)

    // Re-run on theme change so dark/light adjustments stay correct
    window.addEventListener('theme-changed', () => {
        const c = getComputedStyle(document.documentElement)
            .getPropertyValue('--env-primary-color')
            .trim()
        if (c) updateEnvColor(c)
    })
}
