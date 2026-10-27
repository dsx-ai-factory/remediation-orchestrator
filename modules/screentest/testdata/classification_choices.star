# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Only the category contract is needed by the taxonomy parity test.
CHOICES = {
    "GPU": "Hardware GPU failure (ECC, NVLink, thermal, diagnostic)",
    "NETWORK": "InfiniBand/NCCL/network fabric failure",
    "MEMORY": "System or GPU memory subsystem failure",
    "HEALTH": "Health-check failure with ambiguous sub-check",
    "INFRASTRUCTURE": "Scheduler, filesystem, storage, power, or environment issue",
    "SOFTWARE": "Driver/module/test-harness software issue",
    "UNKNOWN": "Insufficient signal to classify confidently",
}
