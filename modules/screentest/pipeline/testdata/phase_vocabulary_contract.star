# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Synthetic vocabulary fixture pins phase names independently of the Go registry.

PHASE = struct(
    NONE = "NONE",
    SNST = "SNST",
    MNST = "MNST",
    MRST = "MRST",
    WLST = "WLST",
    FAST_IN_DOMAIN = "FAST_IN_DOMAIN",
    FAST_CROSS_DOMAIN = "FAST_CROSS_DOMAIN",
    FAST_IN_RACK = "FAST_IN_RACK",
)
