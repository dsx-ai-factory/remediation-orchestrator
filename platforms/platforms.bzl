# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

def get_parent_from_constraints(constraints):
    if "@platforms//os:linux" in constraints:
        if "@platforms//cpu:x86_64" in constraints:
            return ":linux_x86_64"
        return ":linux"
    if "@platforms//os:osx" in constraints:
        return ":macos"
    return "@platforms//host"
