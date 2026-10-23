// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
