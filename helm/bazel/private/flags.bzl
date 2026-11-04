# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Build setting: whether --stamp is set. Private."""

visibility("//...")

NroStampInfo = provider(
    doc = "Whether the build sets --stamp.",
    fields = {"stamp": "bool: True when the build sets --stamp."},
)

def _nro_stamp_setting_impl(ctx):
    return [NroStampInfo(stamp = ctx.attr.stamp)]

nro_stamp_setting = rule(
    implementation = _nro_stamp_setting_impl,
    doc = "Returns NroStampInfo; set stamp with select() on config_setting(values = {\"stamp\": \"1\"}).",
    attrs = {"stamp": attr.bool(mandatory = True)},
)
