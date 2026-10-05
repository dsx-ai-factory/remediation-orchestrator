# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

load("@bazel_tools//tools/build_defs/repo:http.bzl", "http_archive")

_BASE_URL = "https://repo1.maven.org/maven2/io/zonky/test/postgres/"
_VERSION = "16.8.0"

def _url(url_path_part, version = _VERSION, base = _BASE_URL):
    jar_filename = "{}-{}.jar".format(url_path_part, version)
    return "{base}{path}/{version}/{jar}".format(
        base = base,
        path = url_path_part,
        version = version,
        jar = jar_filename,
    )

_PLATFORMS = [
    {
        "platform_suffix": "linux_amd64",
        "sha256": "b00afe061174823aee98b2a83ba880e1064219892fe5664e6431c0d63db706dd",
        "url": _url("embedded-postgres-binaries-linux-amd64"),
        "txz_filename": "postgres-linux-x86_64.txz",
    },
    {
        "platform_suffix": "linux_arm64",
        "sha256": "020308ceabeb89869a5f72510cb4f62b93591ad5649bb6b9d6eb17e2669262cd",
        "url": _url("embedded-postgres-binaries-linux-arm64v8"),
        "txz_filename": "postgres-linux-arm_64.txz",
    },
    {
        "platform_suffix": "darwin_amd64",
        "sha256": "986086375a13c760eaf3771179be27fe033b3abc89adbbf0a14de385101392d5",
        "url": _url("embedded-postgres-binaries-darwin-amd64"),
        "txz_filename": "postgres-darwin-x86_64.txz",
    },
    {
        "platform_suffix": "darwin_arm64",
        "sha256": "346d79900af11848aade208e0ed6dfef7146462dc192929d08b960f16a521f01",
        "url": _url("embedded-postgres-binaries-darwin-arm64v8"),
        "txz_filename": "postgres-darwin-arm_64.txz",
    },
]

# Template for the BUILD file content
_BUILD_FILE_CONTENT_TEMPLATE = """
load("{extract_rule}", "extract_txz")

package(default_visibility = ["//visibility:public"])

# Extract the postgres binaries from the .txz file into a directory
extract_txz(
    name = "extracted_txz",
    src = "{txz_filename}",
)
"""

def dependencies():
    for platform in _PLATFORMS:
        repo_name = "embedded_postgres_{}".format(platform["platform_suffix"])

        http_archive(
            name = repo_name,
            sha256 = platform["sha256"],
            urls = [platform["url"]],
            build_file_content = _BUILD_FILE_CONTENT_TEMPLATE.format(
                extract_rule = Label("//third_party/embedded_postgres:extract_txz.bzl"),
                txz_filename = platform["txz_filename"],
            ),
        )
