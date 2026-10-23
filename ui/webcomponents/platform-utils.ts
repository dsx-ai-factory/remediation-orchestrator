// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

function detectPlatform() {
    const p = navigator.platform?.toLowerCase() ?? ''
    if (p.includes('mac')) return 'mac' as const
    if (p.includes('win')) return 'windows' as const
    return 'linux' as const
}

const value = detectPlatform()

export const platform = {
    value,
    isMac: value === 'mac',
    isWindows: value === 'windows',
    isLinux: value === 'linux',
}
