# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

load("@aspect_bazel_lib//lib:copy_to_bin.bzl", "copy_to_bin")
load("@aspect_rules_js//js:defs.bzl", "js_library")
load("@rules_go//go:def.bzl", "go_library")
load("//rules/go:defs.bzl", "go_test")
load("//rules/swaggo:defs.bzl", "go_swag")

go_library(
    name = "docserver",
    srcs = ["docserver.go"],
    embedsrcs = [
        "swagger.json",
        "templates/docs.html",
    ],
    importpath = "github.com/dsx-ai-factory/remediation-orchestrator/internal/docserver",
    visibility = ["//visibility:public"],
    deps = [
        "//internal/auth/authz",
        "//internal/htmlutil",
        "//internal/md",
        "//internal/scriptrt",
        "@com_github_sourcegraph_conc//panics",
        "@com_github_swaggo_http_swagger_v2//:http-swagger",
    ],
)

go_swag(
    name = "swagger_docs",
    out = "swagger.json",
    tags = ["no-remote"],
    visibility = ["//visibility:public"],
    deps = [
        "//:maestro",
        "//internal/scriptindexer",
        "//internal/scriptserver",
        "//internal/tenant",
        "//internal/workflowserver",
        "//modules/slurm",
    ],
)

copy_to_bin(
    name = "templates_copy_to_bin",
    srcs = [
        ":templates",
    ],
    visibility = ["//visibility:public"],
)

filegroup(
    name = "templates",
    srcs = ["templates/docs.html"],
)

js_library(
    name = "docserver_embedsrcs_eslint",
    srcs = [":templates"],
    visibility = ["//visibility:public"],
    deps = ["//internal/staticfiles:tailwind_srcs_js_library"],
)

go_test(
    name = "docserver_test",
    srcs = ["docserver_test.go"],
    embed = [":docserver"],
    deps = [
        "//internal/scriptrt",
        "//third_party/starlark-go/starlark",
        "@com_github_neilotoole_slogt//:slogt",
    ],
)
