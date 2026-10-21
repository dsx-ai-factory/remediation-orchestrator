// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

// CurrentScript includes visible source and resolved dependency facts so upload
// planning and deployment can prepare the same complete candidate.
type CurrentScript struct {
	Name             string
	Content          string
	ContentsSHA256   string
	Dependencies     map[string]string
	HasTrafficPolicy bool
}

// Snapshot binds visible source and runtime configuration to one tenant generation.
type Snapshot struct {
	Generation                            int64
	ConfigID                              *int64
	ConfigTOML                            *string
	Scripts                               []CurrentScript
	StableScriptsWithUnpinnedDependencies []string
}
