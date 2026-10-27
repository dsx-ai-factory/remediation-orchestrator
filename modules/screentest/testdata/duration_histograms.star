# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Duration buckets are an instrumentation contract, not benchmark baselines.
metrics.define_float_histogram(
    "maestro_screen_test_phase_duration_seconds",
    "Duration of screen test phases in seconds",
    [60.0, 300.0, 600.0, 1800.0, 3600.0, 7200.0, 14400.0, 28800.0, 43200.0, 86400.0],
)
metrics.define_float_histogram(
    "maestro_screen_test_total_duration_seconds",
    "Total duration of screen test workflows in seconds",
    [300.0, 600.0, 1800.0, 3600.0, 7200.0, 14400.0, 28800.0, 43200.0, 86400.0, 172800.0],
)
