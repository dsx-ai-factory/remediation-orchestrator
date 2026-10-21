// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

import { mountBurnupChart } from './screen_test/burnup-chart'

mountBurnupChart({
    mountId: 'domains-burnup-chart-root',
    dataId: 'domains-burnup-chart-data',
    title: 'Domain burnup',
    availableLabel: 'Domains available for screen test',
    completeLabel: 'Domains screen test complete',
    yAxisLabel: 'domains',
})
