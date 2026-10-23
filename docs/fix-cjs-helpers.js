// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
