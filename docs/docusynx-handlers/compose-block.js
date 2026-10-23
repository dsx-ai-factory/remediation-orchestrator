// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

module.exports = {
    transform: async function transformComposeBlock(context) {
        const content = await context.readSiteFile('static/docker-compose.yml')
        return {
            type: 'code',
            language: 'yaml',
            title: 'docker-compose.yml',
            value: content,
        }
    },
}
