// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// maestro-agent-choice component
// Displays agent choice values as styled text (not badges)

class MaestroAgentChoice extends HTMLElement {
    connectedCallback(): void {
        const choice = this.getAttribute('choice') || ''
        this.textContent = choice
    }
}

// Register the custom element
export default function registerMaestroAgentChoice(): void {
    if (!customElements.get('maestro-agent-choice')) {
        customElements.define('maestro-agent-choice', MaestroAgentChoice)
    }
}
