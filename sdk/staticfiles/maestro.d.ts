// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import type { DisplayModal } from '../../ui/webcomponents/modal_types'

/**
 * Ambient type for window.maestro, assigned at runtime by
 * maestro_global (ui/webcomponents/maestro_global.ts).
 *
 * Only the subset used by staticfiles scripts is declared here.
 * The canonical definition lives in maestro_global.ts.
 */
declare global {
    interface Window {
        /**
         * User capabilities resolved server-side from the session's RBAC role.
         * Keyed by scope string (e.g. "script:admin"). Set once on full page load.
         */
        maestroCaps: Record<string, boolean>
        maestro: {
            displayNotification: (options: {
                title: string
                description?: string
                link?: { text: string; href: string }
                type?: 'success' | 'warning' | 'error' | 'info'
            }) => void
            displayError: (options: { title: string; error?: Error }) => void
            displayModal: DisplayModal
            copyToClipboard: (
                text: string,
                options: {
                    tooltipTrigger: HTMLElement
                }
            ) => Promise<boolean>
            useSharedTooltip: (options: { id: string; style?: string }) => void
            useSharedDropdown: (options: { id: string }) => void
            refreshSharedTooltips: () => void
            refreshSharedDropdowns: () => void
            fetch: typeof fetch
            navigate: (url: string) => string
            platform: {
                isMac: boolean
                isWindows: boolean
                isLinux: boolean
            }
        }
    }
}
