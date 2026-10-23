# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

load(":repositories.bzl", "dependencies")

def _non_module_deps_impl(_ctx):
    dependencies()

non_module_deps = module_extension(
    implementation = _non_module_deps_impl,
)
