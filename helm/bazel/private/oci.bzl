# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""nro_helm_oci, nro_oci_bundle and their providers. Private; load them from //bazel:defs.bzl."""

load(":chart.bzl", "NroChartInfo")
load(":common.bzl", "IMAGE_ATTR", "image_layout", "run_offline")

visibility("//...")

NroOciInfo = provider(
    doc = "An OCI image layout and the digest of its root manifest or index.",
    fields = {
        "layout": "Directory: the OCI image layout.",
        "digest_file": "File: the root digest, sha256:<hex> and a newline.",
    },
)

NroProvenanceInfo = provider(
    doc = "The unsigned in-toto provenance statement of an nro_oci_bundle; docs/reference/bundle-format.md describes it.",
    fields = {
        "statement": "File: `<name>.provenance.json`, the statement as compact JSON.",
    },
)

IMAGE_ACQUISITIONS = ["supplied", "local-build-target"]

def logical_name(label):
    """A target name without configuration or output paths: //pkg:name, or @@repo//pkg:name outside the main repository."""
    name = "//{}:{}".format(label.package, label.name)
    return "@@" + label.repo_name + name if label.repo_name else name

def _declare_layout(ctx):
    return (
        ctx.actions.declare_directory(ctx.label.name),
        ctx.actions.declare_file(ctx.label.name + ".digest"),
    )

def _layout_providers(layout, digest, default = [], **groups):
    return [
        DefaultInfo(files = depset([layout, digest] + default)),
        OutputGroupInfo(layout = depset([layout]), digest = depset([digest]), **groups),
        NroOciInfo(layout = layout, digest_file = digest),
    ]

_WRITER = attr.label(
    default = Label(":oci"),
    executable = True,
    cfg = "exec",
)

def _nro_helm_oci_impl(ctx):
    chart = ctx.attr.chart[NroChartInfo]
    layout, digest = _declare_layout(ctx)
    args = ctx.actions.args()
    args.add("chart")
    args.add("--archive", chart.archive)
    args.add("--metadata", chart.metadata)
    args.add("--layout", layout.path)
    args.add("--digest", digest)
    run_offline(ctx, ctx.executable._writer, args, [chart.archive, chart.metadata], [layout, digest], "NroHelmOci", "Writing Helm chart OCI layout %{label}")
    return _layout_providers(layout, digest) + [chart]

nro_helm_oci = rule(
    implementation = _nro_helm_oci_impl,
    doc = """A native Helm chart OCI manifest in an OCI image layout, as helm push stores a chart.

The nro_helm_oci section of docs/reference/bazel-rules.md is the contract.""",
    attrs = {
        "chart": attr.label(
            mandatory = True,
            providers = [NroChartInfo],
            doc = "An nro_helm_package target.",
        ),
        "_writer": _WRITER,
    },
)

def _nro_oci_bundle_impl(ctx):
    layout, digest = _declare_layout(ctx)
    provenance = ctx.actions.declare_file(ctx.label.name + ".provenance.json")
    parameters = {
        "subject": logical_name(ctx.label),
        "charts": [logical_name(chart.label) for chart in ctx.attr.charts],
    }
    args = ctx.actions.args()
    args.add("bundle")
    args.add("--layout", layout.path)
    args.add("--digest", digest)
    direct = []
    for chart in ctx.attr.charts:
        info = chart[NroOciInfo]
        args.add_all("--chart", [info.layout.path, info.digest_file], expand_directories = False)
        direct += [info.layout, info.digest_file]
    transitive = []
    if ctx.attr.image:
        image = ctx.attr.image[DefaultInfo]
        image_dir = image_layout(ctx)
        args.add("--image", image_dir.path)
        direct.append(image_dir)
        parameters["image"] = {
            "name": logical_name(ctx.attr.image.label),
            "acquisition": ctx.attr.image_acquisition,
        }

        # A layout may hold links into other outputs that its runfiles carry.
        if image.default_runfiles:
            transitive.append(image.default_runfiles.files)
    elif ctx.attr.image_acquisition != "supplied":
        fail("{}: image_acquisition {} needs an image".format(ctx.label, ctx.attr.image_acquisition))

    # Target names and the declared acquisition come from analysis; the writer
    # takes every digest from the descriptors it validates.
    parameters_file = ctx.actions.declare_file(ctx.label.name + ".provenance-parameters.json")
    ctx.actions.write(parameters_file, json.encode(parameters))
    args.add("--provenance-parameters", parameters_file)
    args.add("--provenance", provenance)
    direct.append(parameters_file)
    run_offline(
        ctx,
        ctx.executable._writer,
        args,
        depset(direct, transitive = transitive),
        [layout, digest, provenance],
        "NroOciBundle",
        "Writing OCI bundle %{label}",
    )
    return _layout_providers(layout, digest, [provenance], provenance = depset([provenance])) + [
        NroProvenanceInfo(statement = provenance),
    ]

nro_oci_bundle = rule(
    implementation = _nro_oci_bundle_impl,
    doc = """An OCI image index of Helm chart manifests and, optionally, one container image, with an unsigned provenance statement.

The nro_oci_bundle section of docs/reference/bazel-rules.md is the contract;
docs/reference/bundle-format.md describes the layout and the statement.""",
    attrs = {
        "charts": attr.label_list(
            mandatory = True,
            allow_empty = False,
            providers = [[NroOciInfo, NroChartInfo]],
            doc = "nro_helm_oci targets; chart names must differ.",
        ),
        "image": IMAGE_ATTR,
        "image_acquisition": attr.string(
            default = "supplied",
            values = IMAGE_ACQUISITIONS,
            doc = "How the image was obtained, as the provenance declares it: supplied (any OCI layout given to the bundle) or local-build-target (an image target built in this Bazel build). A declaration, not evidence of source correspondence. Needs image unless supplied.",
        ),
        "_writer": _WRITER,
    },
)
