# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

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
