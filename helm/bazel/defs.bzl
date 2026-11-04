# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Public Bazel rules for Helm chart packages, chart OCI layouts and OCI bundles.

Build actions never publish or sign; nro_oci_attest and nro_oci_publish declare launchers
that do so only when run. Contract: docs/reference/bazel-rules.md.
"""

load("//bazel/private:chart.bzl", _NroChartInfo = "NroChartInfo", _nro_helm_package = "nro_helm_package")
load("//bazel/private:charts_with_image.bzl", _nro_charts_with_image_bundle = "nro_charts_with_image_bundle")
load("//bazel/private:launchers.bzl", _nro_oci_attest = "nro_oci_attest", _nro_oci_publish = "nro_oci_publish")
load(
    "//bazel/private:oci.bzl",
    _NroOciInfo = "NroOciInfo",
    _NroProvenanceInfo = "NroProvenanceInfo",
    _nro_helm_oci = "nro_helm_oci",
    _nro_oci_bundle = "nro_oci_bundle",
)

NroChartInfo = _NroChartInfo
NroOciInfo = _NroOciInfo
NroProvenanceInfo = _NroProvenanceInfo
nro_charts_with_image_bundle = _nro_charts_with_image_bundle
nro_helm_oci = _nro_helm_oci
nro_helm_package = _nro_helm_package
nro_oci_attest = _nro_oci_attest
nro_oci_bundle = _nro_oci_bundle
nro_oci_publish = _nro_oci_publish
