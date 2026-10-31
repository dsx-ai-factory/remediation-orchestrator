// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

// ModuleConfig holds optional configuration for the noderegistry module.
type ModuleConfig struct {
	EnableKnowledgeGraphSync bool `toml:"enable_knowledge_graph_sync" json:"enable_knowledge_graph_sync,omitempty"`
	EnableAtomicSync         bool `toml:"enable_atomic_sync" json:"enable_atomic_sync,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	return nil
}

// AutoLoad marks noderegistry as present on every tenant: ssh, slurm and
// most hardware modules load it as a hard dependency, and its table only
// tunes it.
func (ModuleConfig) AutoLoad() bool { return true }
