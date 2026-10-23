# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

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
