# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: LicenseRef-NvidiaProprietary
#
# NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
# property and proprietary rights in and to this material, related
# documentation and any modifications thereto. Any use, reproduction,
# disclosure or distribution of this material and related documentation
# without an express license agreement from NVIDIA CORPORATION or
# its affiliates is strictly prohibited.

"""npm packages the vite frontend build reads."""

# A build that bundles these sources on top of its own loads this list, so the
# two builds cannot drift on what the public entries need.
FRONTEND_NPM_DEPS = [
    "//:node_modules/@amplitude/analytics-browser",
    "//:node_modules/@codemirror/autocomplete",
    "//:node_modules/@codemirror/commands",
    "//:node_modules/@codemirror/lang-python",
    "//:node_modules/@codemirror/language",
    "//:node_modules/@codemirror/lint",
    "//:node_modules/@codemirror/search",
    "//:node_modules/@codemirror/state",
    "//:node_modules/@codemirror/view",
    "//:node_modules/@lezer/highlight",
    "//:node_modules/@nvidia-elements/code",
    "//:node_modules/@nvidia-elements/core",
    "//:node_modules/@nvidia-elements/monaco",
    "//:node_modules/@nvidia-elements/styles",
    "//:node_modules/@nvidia-elements/themes",
    "//:node_modules/@nvidia/foundations-tailwind-plugin",
    "//:node_modules/@sgratzl/chartjs-chart-boxplot",
    "//:node_modules/@tailwindcss/vite",
    "//:node_modules/@vitejs/plugin-react",
    "//:node_modules/chart.js",
    "//:node_modules/chartjs-chart-error-bars",
    "//:node_modules/htmx.org",
    "//:node_modules/idiomorph",
    "//:node_modules/react",
    "//:node_modules/react-chartjs-2",
    "//:node_modules/react-dom",
    "//:node_modules/rollup-plugin-visualizer",
    "//:node_modules/tailwindcss",
    "//:node_modules/vite",
    "//:node_modules/vite-plugin-compression2",
]
