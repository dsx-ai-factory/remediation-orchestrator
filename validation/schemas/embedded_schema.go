// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package schemas

import "embed"

// FS contains bundled schema files (built at build time by genrules in BUILD.bazel).
// Results schemas are embedded as <version>_bundled.json; dispatch schemas are embedded
// as dispatch_<version>_bundled.json.
//
//go:embed 1.0.1_bundled.json
//go:embed 1.0.2_bundled.json
//go:embed 2.0.0_bundled.json
//go:embed 2.1.0_bundled.json
//go:embed 3.0.0_bundled.json
//go:embed dispatch_3.0.0_bundled.json
var FS embed.FS
