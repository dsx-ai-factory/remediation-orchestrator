// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Post-babel webpack loader: converts ESM babel runtime helper imports back to
// CJS requires. Docusaurus's babel preset injects `import ... from
// "@babel/runtime/helpers/esm/..."` into CJS files. Webpack sees the ESM import
// and promotes the module to harmony, breaking bare `exports.xxx` references.
// This loader runs after babel (enforce: 'post') and before webpack parses.
module.exports = function fixCjsHelpers(source) {
    return source.replace(
        /import\s+(\w+)\s+from\s*["']([^"']*\/helpers\/esm\/[^"']+)["'];?/g,
        function (_match, name, importPath) {
            var cjsPath = importPath.replace('/helpers/esm/', '/helpers/')
            return 'var ' + name + ' = require("' + cjsPath + '");'
        }
    )
}
