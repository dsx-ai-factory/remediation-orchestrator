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
    mountId: 'nodes-burnup-chart-root',
    dataId: 'nodes-burnup-chart-data',
    title: 'Node burnup',
    availableLabel: 'Nodes available for screen test',
    completeLabel: 'Nodes screen test complete',
    yAxisLabel: 'nodes',
})
