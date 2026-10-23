# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# DO NOT EDIT. Make changes to packages.yaml, and run
#
#    bazel run //validation/images/debian_curl/apt:update
#
# to regenerate this file.

packages = [
    "curl",
    "ipmitool",
    "infiniband-diags",
    "jq",
    "tesseract-ocr",
]
