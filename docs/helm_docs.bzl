# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""A docs-only repository with the Helm manuals that the site publishes.

The Helm module under helm/ is an independent Bazel module with its own
dependencies and tools. The documentation needs only its Markdown, so this
repository exposes exactly the files listed in the inventory, at their paths
relative to the Helm module root, in one synthetic package. The original Helm
BUILD files, Python and tool repositories are never loaded.

The Helm module is the helm/ directory of the declaring module, never resolved
against the workspace root, so it is found whether this module is the root
module or a dependency of another root. The declaring module's directory is
found from the real path of the inventory, which must be the module's
docs/helm_docs.json.
"""

def _clean_relative(path):
    if not path or path.startswith("/") or "\\" in path:
        return False
    for part in path.split("/"):
        if part in ("", ".", ".."):
            return False
    return True

def _helm_docs_repository_impl(rctx):
    inventory_label = rctx.attr.inventory
    if inventory_label.package != "docs" or inventory_label.name != "helm_docs.json":
        fail("inventory must be the declaring module's //docs:helm_docs.json, got %s" % inventory_label)
    inventory_path = rctx.path(inventory_label).realpath
    module_dir = inventory_path.dirname.dirname
    helm_root = module_dir.get_child("helm")
    if not helm_root.exists or not helm_root.is_dir:
        fail("Helm module directory %s does not exist" % helm_root)

    inventory = json.decode(rctx.read(inventory_path, watch = "yes"))
    if type(inventory) != "list" or not inventory:
        fail("%s must be a non-empty list of Helm documents" % rctx.attr.inventory)
    sources = []
    for doc in inventory:
        source = doc.get("source") if type(doc) == "dict" else None
        if type(source) != "string" or not _clean_relative(source) or not source.endswith(".md") or source in sources:
            fail("invalid or duplicate Helm document source in %s: %r" % (rctx.attr.inventory, doc))
        path = helm_root.get_child(source)
        if not path.exists or path.is_dir:
            fail("Helm document %s listed in %s does not exist under %s" % (source, rctx.attr.inventory, helm_root))
        rctx.watch(path)
        rctx.symlink(path, source)
        sources.append(source)

    rctx.file("BUILD.bazel", """\
exports_files({sources}, visibility = ["//visibility:public"])

filegroup(
    name = "docs",
    srcs = {sources},
    visibility = ["//visibility:public"],
)
""".format(sources = json.encode_indent(sources, prefix = "", indent = "    ")))

helm_docs_repository = repository_rule(
    implementation = _helm_docs_repository_impl,
    attrs = {
        "inventory": attr.label(
            mandatory = True,
            doc = "The JSON inventory of published Helm documents, each with a source path.",
        ),
    },
    local = True,
    doc = "Exposes only the inventoried Helm Markdown files.",
)
