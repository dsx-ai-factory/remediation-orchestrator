// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { mountBurnupChart } from './screen_test/burnup-chart'

mountBurnupChart({
    mountId: 'nodes-burnup-chart-root',
    dataId: 'nodes-burnup-chart-data',
    title: 'Node burnup',
    availableLabel: 'Nodes available for screen test',
    completeLabel: 'Nodes screen test complete',
    yAxisLabel: 'nodes',
})
