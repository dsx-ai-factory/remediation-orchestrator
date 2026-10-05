// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/**
 * @file This file implements a custom <file-size> element to display file
 * sizes. Set the `bytes` attribute to the raw number of bytes and it will
 * display it in a human readable format.
 *
 * There are two display formats: metric and IEC. The metric format uses 1000^n
 * as the unit (e.g. 1000 bytes = 1 kB), while the IEC format uses 1024^n as the
 * unit (e.g. 1024 bytes = 1 KiB). For more details, see
 * https://en.wikipedia.org/wiki/Byte#Multiple-byte_units
 *
 * By default, <file-size> will initially display in the metric format, but the
 * user can click on it to toggle between the two formats.
 *
 * Example usage:
 *     <file-size bytes="1572864"></file-size>
 * will render as "1.6 MB". When the user clicks on it, it will update to
 * "1.5 MiB".
 */

type DisplayFormat = 'metric' | 'iec'

const DISPLAY_FORMAT_CHANGED_EVENT = 'display-format-changed' as const

function humanizeBytes(bytes: number, displayFormat: DisplayFormat): string {
    const unit = displayFormat === 'metric' ? 1000 : 1024
    if (bytes < unit) {
        return `${bytes} B`
    }
    let div = unit
    let exp = 0
    for (let n = bytes / unit; n >= unit; n /= unit) {
        div *= unit
        exp++
    }
    const units =
        displayFormat === 'metric'
            ? ['kB', 'MB', 'GB', 'TB', 'PB', 'EB']
            : ['KiB', 'MiB', 'GiB', 'TiB', 'PiB', 'EiB']
    return `${(bytes / div).toFixed(1)} ${units[exp]}`
}

/**
 * The <file-size> element implementation.
 */
class FileSize extends HTMLElement {
    private static _displayFormat: DisplayFormat = 'metric'
    private static _altTextFormatter = new Intl.NumberFormat(undefined, {
        style: 'unit',
        unit: 'byte',
        unitDisplay: 'long',
    })

    private _bytes = 0
    private _displayFormatChangedListener: () => void

    static get observedAttributes(): string[] {
        return ['bytes']
    }

    constructor() {
        super()
        this.classList.add('inline')
        this.addEventListener('click', () => {
            FileSize._displayFormat =
                FileSize._displayFormat === 'metric' ? 'iec' : 'metric'
            window.dispatchEvent(new CustomEvent(DISPLAY_FORMAT_CHANGED_EVENT))
        })
        this._displayFormatChangedListener = () => {
            this.render()
        }
    }

    connectedCallback(): void {
        window.addEventListener(
            DISPLAY_FORMAT_CHANGED_EVENT,
            this._displayFormatChangedListener
        )
        this.render()
    }

    disconnectedCallback(): void {
        window.removeEventListener(
            DISPLAY_FORMAT_CHANGED_EVENT,
            this._displayFormatChangedListener
        )
    }

    attributeChangedCallback(
        name: string,
        oldValue: string,
        newValue: string
    ): void {
        if (oldValue !== newValue) {
            switch (name) {
                case 'bytes':
                    const newBytes = Number(newValue)
                    if (
                        !isNaN(newBytes) &&
                        Number.isInteger(newBytes) &&
                        newBytes >= 0
                    ) {
                        this._bytes = newBytes
                    } else {
                        this._bytes = NaN
                    }
                    this.render()
                    break
            }
        }
    }

    private render(): void {
        if (isNaN(this._bytes)) {
            this.title = 'the bytes attribute must be a non-negative integer'
            this.textContent = 'invalid bytes'
        } else {
            this.title = FileSize._altTextFormatter.format(this._bytes)
            this.textContent = humanizeBytes(
                this._bytes,
                FileSize._displayFormat
            )
        }
    }
}

// Register the custom element and export the registration function
export default function registerFileSize(): void {
    if (!customElements.get('file-size')) {
        customElements.define('file-size', FileSize)
    }
}
