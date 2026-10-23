// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { MaestroTag } from './maestro_tag'

if (!customElements.get('maestro-tag')) {
    customElements.define('maestro-tag', MaestroTag)
}

declare global {
    interface HTMLElementTagNameMap {
        'maestro-tag': MaestroTag
    }
}
