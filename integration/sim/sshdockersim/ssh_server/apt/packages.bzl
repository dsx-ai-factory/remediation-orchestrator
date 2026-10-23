# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# DO NOT EDIT. Make changes to packages.yaml, and run
#
#    bazel run //integration/sim/sshdockersim/ssh_server/apt:update
#
# to regenerate this file.

packages = [
    "openssh-server",
    "sudo-ldap",
    "login",
]
