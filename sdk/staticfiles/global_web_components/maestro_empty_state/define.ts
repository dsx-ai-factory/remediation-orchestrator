// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { MaestroEmptyState } from './maestro_empty_state'

function define() {
    if (!customElements.get('maestro-empty-state')) {
        customElements.define('maestro-empty-state', MaestroEmptyState)
    }
}
define()

declare global {
    interface HTMLElementTagNameMap {
        'maestro-empty-state': MaestroEmptyState
    }
}
