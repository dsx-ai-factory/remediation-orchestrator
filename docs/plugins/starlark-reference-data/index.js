// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
