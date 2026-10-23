// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
