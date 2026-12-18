// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import process from 'node:process'

const directory = resolve(process.argv[2])
const manifest = JSON.parse(
    await readFile(resolve(directory, '.vite/manifest.json'), 'utf8')
)
const entry = manifest['consumer.tsx']
assert.ok(entry?.isEntry, 'the consumer must be a built entry point')
const javascript = await readFile(resolve(directory, entry.file), 'utf8')
assert.match(javascript, /TagsInput/)
assert.match(javascript, /ChartLegend/)
const stylesheetPaths = new Set()
const visited = new Set()
function collectStyles(key) {
    if (visited.has(key)) return
    visited.add(key)
    const chunk = manifest[key]
    assert.ok(chunk, `manifest reference must resolve: ${key}`)
    for (const imported of chunk.imports || []) collectStyles(imported)
    for (const path of chunk.css || []) stylesheetPaths.add(path)
}
collectStyles('consumer.tsx')
assert.ok(stylesheetPaths.size, 'component styles must be extracted')
const styles = await Promise.all(
    [...stylesheetPaths].map(function readStyles(path) {
        return readFile(resolve(directory, path), 'utf8')
    })
)
assert.ok(
    styles.join('\n').includes('.chart-legend'),
    'co-located component CSS must be included'
)
assert.ok(
    /\.bg-red-50[{:]/.test(styles.join('\n')),
    'Tailwind must scan classes in shared TSX components'
)
assert.doesNotMatch(
    styles.join('\n'),
    /\.cm-editor/,
    'application editor styles must stay out of the component package'
)

const packageDirectory = resolve(process.argv[3])
const { readdir } = await import('node:fs/promises')
const files = await readdir(packageDirectory, { recursive: true })
for (const path of files) {
    assert.ok(
        !/(?:^|\/)(?:bundle\.js|vite\.config\.ts|maestro_tags\.ts|themes\/solarized\.css)$/.test(
            path
        ),
        `application source leaked into package: ${path}`
    )
}
const metadata = JSON.parse(
    await readFile(resolve(packageDirectory, 'package.json'), 'utf8')
)
assert.ok(metadata.exports['./hooks'])
assert.ok(metadata.exports['./charts'])
assert.ok(
    !files.some(function editorTheme(path) {
        return path.startsWith('sdk/staticfiles/themes/')
    }),
    'application editor themes must stay outside the component package'
)
