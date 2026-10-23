// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package signalstore

type ModuleConfig struct {
	// DisableCleanup keeps the module from deleting signals for workflows that have stopped.
	// Test that use MockDB will fail with out this being set.
	DisableCleanup bool `json:"disable_cleanup,omitempty"  yaml:"disable_cleanup,omitempty"  toml:"disable_cleanup,omitempty"`
}

func (cfg ModuleConfig) Validate() error {
	return nil
}
