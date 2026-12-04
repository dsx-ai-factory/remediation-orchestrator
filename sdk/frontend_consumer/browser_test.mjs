// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { resolve, extname } from 'node:path'
import process from 'node:process'
import { setTimeout, clearTimeout } from 'node:timers'
import { URL } from 'node:url'

assert.ok(
    process.env.CHROME_BIN,
    'Set CHROME_BIN to an installed Chromium executable'
)
const directory = resolve(process.argv[2])
const types = {
    '.html': 'text/html',
    '.js': 'text/javascript',
    '.css': 'text/css',
    '.woff2': 'font/woff2',
}
let pass
let fail
const completed = new Promise(function completion(resolve, reject) {
    pass = resolve
    fail = reject
})
const server = createServer(async function serve(request, response) {
    const path = new URL(request.url, 'http://localhost').pathname
    if (request.method === 'POST' && path === '/__test_result') {
        let result = ''
        for await (const chunk of request) result += chunk
        response.writeHead(204).end()
        pass(result)
        return
    }
    const file = resolve(directory, path === '/' ? 'index.html' : `.${path}`)
    if (!file.startsWith(`${directory}/`)) {
        response.writeHead(403).end()
        return
    }
    try {
        response.setHeader(
            'Content-Type',
            types[extname(file)] || 'application/octet-stream'
        )
        response.end(await readFile(file))
    } catch {
        response.writeHead(404).end()
    }
})
await new Promise(function listen(resolve) {
    server.listen(0, '127.0.0.1', resolve)
})
const address = server.address()
const chrome = spawn(
    process.env.CHROME_BIN,
    [
        '--headless',
        '--disable-gpu',
        '--no-first-run',
        '--no-default-browser-check',
        '--disable-background-networking',
        '--disable-component-update',
        // The fixture serves its own assets; remote font services are not required.
        '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1',
        `--user-data-dir=${resolve(process.env.TEST_TMPDIR, 'chrome')}`,
        `http://127.0.0.1:${address.port}/`,
    ],
    { stdio: ['ignore', 'ignore', 'pipe'] }
)
let errors = ''
chrome.stderr.on('data', function append(data) {
    errors += data
})
chrome.on('error', fail)
chrome.on('exit', function exited(code) {
    fail(new Error(`Chromium exited before reporting results: ${code}`))
})
const deadline = setTimeout(function expired() {
    fail(
        new Error(
            `Chromium did not report within 45 seconds: ${errors.slice(-2000)}`
        )
    )
}, 45000)
try {
    // Wait for the page's assertions, independently of browser update processes.
    assert.equal(await completed, 'PASS')
} finally {
    clearTimeout(deadline)
    chrome.kill('SIGKILL')
    chrome.stderr.destroy()
    chrome.unref()
    server.closeAllConnections()
    server.close()
}
