// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

function nveDocusaurusTheme() {
    return {
        name: 'maestro-nve-docusaurus-theme',
        getClientModules() {
            return [require.resolve('./client.js')]
        },
    }
}

module.exports = nveDocusaurusTheme
