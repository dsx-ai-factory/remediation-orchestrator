// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { describe, expect, test } from '@jest/globals'
import registerFileSize from './file_size'

describe('file_size', () => {
    test('valid <file-size> elements', () => {
        registerFileSize()
        document.body.innerHTML = `
            <file-size bytes="0"           data-expected-metric="0 B"      data-expected-iec="0 B"></file-size>
            <file-size bytes="1"           data-expected-metric="1 B"      data-expected-iec="1 B"></file-size>
            <file-size bytes="100"         data-expected-metric="100 B"    data-expected-iec="100 B"></file-size>
            <file-size bytes="1000"        data-expected-metric="1.0 kB"   data-expected-iec="1000 B"></file-size>
            <file-size bytes="1023"        data-expected-metric="1.0 kB"   data-expected-iec="1023 B"></file-size>
            <file-size bytes="1024"        data-expected-metric="1.0 kB"   data-expected-iec="1.0 KiB"></file-size>
            <file-size bytes="1025"        data-expected-metric="1.0 kB"   data-expected-iec="1.0 KiB"></file-size>
            <file-size bytes="1536"        data-expected-metric="1.5 kB"   data-expected-iec="1.5 KiB"></file-size>
            <file-size bytes="1048576"     data-expected-metric="1.0 MB"   data-expected-iec="1.0 MiB"></file-size>
            <file-size bytes="1572864"     data-expected-metric="1.6 MB"   data-expected-iec="1.5 MiB"></file-size>
            <file-size bytes="271828183"   data-expected-metric="271.8 MB" data-expected-iec="259.2 MiB"></file-size>
            <file-size bytes="1073741824"  data-expected-metric="1.1 GB"   data-expected-iec="1.0 GiB"></file-size>
            <file-size bytes="10737418240" data-expected-metric="10.7 GB"  data-expected-iec="10.0 GiB"></file-size>
            <file-size bytes="31415926535" data-expected-metric="31.4 GB"  data-expected-iec="29.3 GiB"></file-size>
        `

        // Test the metric format.
        for (const testCaseElement of document.querySelectorAll('file-size')) {
            const expectedTextContent = testCaseElement.getAttribute(
                'data-expected-metric'
            )
            expect(testCaseElement.textContent).toBe(expectedTextContent)
        }

        // Click on a <file-size> element to toggle to IEC format.
        document.querySelector('file-size')!.dispatchEvent(new Event('click'))

        // Test the IEC format.
        for (const testCaseElement of document.querySelectorAll('file-size')) {
            const expectedTextContent =
                testCaseElement.getAttribute('data-expected-iec')
            expect(testCaseElement.textContent).toBe(expectedTextContent)
        }
    })

    test('invalid <file-size> elements', () => {
        registerFileSize()
        document.body.innerHTML = `
            <file-size bytes=""></file-size>
        `

        const testCaseElement = document.querySelector('file-size')!
        for (const testBytesValue of ['invalid', '-4', '0.5', 'ten', 'NaN']) {
            testCaseElement.setAttribute('bytes', testBytesValue)
            expect(testCaseElement.textContent).toBe('invalid bytes')
        }
    })
})
