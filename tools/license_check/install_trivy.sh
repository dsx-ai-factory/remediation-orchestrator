#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

TRIVY_VERSION=0.71.2
TRIVY_SHA256=0510e71e2fd39bf863856d499c8dc19feb4e7336546394c502a8f5cc7ab27460

archive="${RUNNER_TEMP}/trivy.tar.gz"
curl --fail --location --retry 3 \
	--output "${archive}" \
	"https://github.com/aquasecurity/trivy/releases/download/v${TRIVY_VERSION}/trivy_${TRIVY_VERSION}_Linux-64bit.tar.gz"
echo "${TRIVY_SHA256}  ${archive}" | sha256sum --check -
tar --extract --gzip --file "${archive}" --directory "${RUNNER_TEMP}" trivy
"${RUNNER_TEMP}/trivy" --version
