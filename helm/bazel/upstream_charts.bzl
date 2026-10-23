# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""The upstream chart archives pinned in helmfile/locks/upstream.lock.json.

The repository @nro_upstream_charts holds each archive at
content/<first two hex digits>/<sha256>.chart, the layout of Helm 4's content
cache, so tests/validate.py renders the upstream charts without a network.
Bazel downloads each archive from the lock's url and checks the lock's sha256.
"""

_LOCK = Label("//:helmfile/locks/upstream.lock.json")

def _upstream_charts_repo_impl(rctx):
    lock = json.decode(rctx.read(rctx.attr.lock))
    paths = []
    for chart in lock["charts"]:
        for key in ("chart", "version", "url", "sha256"):
            if not chart.get(key):
                fail("{}: every chart needs a non-empty {}".format(rctx.attr.lock, key))
        sha256 = chart["sha256"]
        path = "content/{}/{}.chart".format(sha256[:2], sha256)
        rctx.download(url = chart["url"], output = path, sha256 = sha256)
        paths.append(path)
    rctx.file("BUILD.bazel", """filegroup(
    name = "charts",
    srcs = {},
    visibility = ["//visibility:public"],
)
""".format(repr(paths)))

_upstream_charts_repo = repository_rule(
    implementation = _upstream_charts_repo_impl,
    attrs = {"lock": attr.label(allow_single_file = True)},
)

def _upstream_charts_impl(mctx):
    _upstream_charts_repo(name = "nro_upstream_charts", lock = _LOCK)
    return mctx.extension_metadata(reproducible = True)

upstream_charts = module_extension(implementation = _upstream_charts_impl)
