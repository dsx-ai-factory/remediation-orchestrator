// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

const fs = require('fs')
const path = require('path')

module.exports = function starlarkReferenceDataPlugin(context) {
    return {
        name: 'starlark-reference-data',
        async loadContent() {
            const dataPath = path.join(
                context.siteDir,
                'static',
                'data',
                'starlark-reference.json'
            )
            if (!fs.existsSync(dataPath)) {
                throw new Error(
                    'Missing generated Starlark reference data. Run the docs through Bazel so //docs:gen_starlark_reference is available.'
                )
            }

            return {
                reference: JSON.parse(fs.readFileSync(dataPath, 'utf-8')),
            }
        },
        async contentLoaded({ content, actions }) {
            actions.setGlobalData(content)
        },
    }
}
