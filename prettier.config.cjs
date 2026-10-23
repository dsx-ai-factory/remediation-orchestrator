// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

/**
 * @see https://prettier.io/docs/configuration
 * @type {import("prettier").Config}
 */
const config = {
    trailingComma: 'es5',
    tabWidth: 4,
    semi: false,
    singleQuote: true,
    overrides: [
        {
            files: ['*.html', '*.css'],
            options: {
                singleAttributePerLine: true,
                printWidth: 160,
                htmlWhitespaceSensitivity: 'strict',
            },
        },
    ],
}

module.exports = config
