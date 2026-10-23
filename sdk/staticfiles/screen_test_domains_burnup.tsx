// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import { mountBurnupChart } from './screen_test/burnup-chart'

mountBurnupChart({
    mountId: 'domains-burnup-chart-root',
    dataId: 'domains-burnup-chart-data',
    title: 'Domain burnup',
    availableLabel: 'Domains available for screen test',
    completeLabel: 'Domains screen test complete',
    yAxisLabel: 'domains',
})
