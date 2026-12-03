// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { beforeAll, afterEach, test, expect } from '@jest/globals'
import { readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import process from 'node:process'
import { setTimeout } from 'node:timers'

const { window, document, HTMLInputElement, Event } = globalThis

let mountFixture
let root
beforeAll(async function loadBuiltConsumer() {
    window.matchMedia = function matchMedia() {
        return {
            matches: false,
            addEventListener() {},
            removeEventListener() {},
        }
    }
    const directory = resolve(process.env.CONSUMER_DIST)
    const manifest = JSON.parse(
        await readFile(resolve(directory, '.vite/manifest.json'), 'utf8')
    )
    const entry = manifest['consumer.tsx']
    const consumer = await import(
        pathToFileURL(resolve(directory, entry.file)).href
    )
    mountFixture = consumer.mountFixture
})
afterEach(function cleanup() {
    root?.unmount()
    document.body.replaceChildren()
})
function mount() {
    const container = document.createElement('div')
    document.body.append(container)
    root = mountFixture(container)
}
function wait(milliseconds = 30) {
    return new Promise(function pause(resolve) {
        setTimeout(resolve, milliseconds)
    })
}

test('renders JSX components without Maestro globals and publishes theme changes', async function render() {
    expect(window.maestro).toBeUndefined()
    mount()
    expect(document.querySelector('.chart-legend')).not.toBeNull()
    let changes = 0
    window.addEventListener(
        'theme-changed',
        function changed() {
            changes++
        },
        { once: true }
    )
    const dark = [...document.querySelectorAll('nve-menu-item')].find(
        function dark(item) {
            return item.textContent.trim() === 'Dark'
        }
    )
    dark.click()
    await wait()
    expect(document.documentElement.getAttribute('nve-theme')).toMatch(/^dark/)
    expect(changes).toBe(1)
})

test('uses the supplied suggestion client and exported hooks', async function interactions() {
    mount()
    const input = document.querySelector('input')
    Object.getOwnPropertyDescriptor(
        HTMLInputElement.prototype,
        'value'
    ).set.call(input, 'data')
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await wait(650)
    expect(document.getElementById('request').textContent).toContain(
        '/suggestions?search=data'
    )
    document.getElementById('fetch-hook').click()
    await wait()
    expect(document.getElementById('fetch-hook').textContent).toBe('loaded')
})
