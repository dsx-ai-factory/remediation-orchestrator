// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { MaestroRange } from './maestro_range'

if (!customElements.get('maestro-range')) {
    customElements.define('maestro-range', MaestroRange)
}

declare global {
    interface HTMLElementTagNameMap {
        'maestro-range': MaestroRange
    }
}
