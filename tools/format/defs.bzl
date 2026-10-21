# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""Formatters for Remediation Orchestrator, shared with builds that depend on this module."""

FORMATTERS = {
    # You can use standard gofmt instead of stricter gofumpt:
    "go": str(Label("@multitool//tools/gofumpt")),
    "html": str(Label("//tools/format:prettier")),
    "javascript": str(Label("//tools/format:prettier")),
    "python": str(Label("@multitool//tools/ruff")),
    "shell": str(Label("@aspect_rules_lint//format:shfmt")),
    "starlark": str(Label("@buildifier_prebuilt//:buildifier")),
}
