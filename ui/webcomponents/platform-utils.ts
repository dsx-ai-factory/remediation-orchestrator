// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
