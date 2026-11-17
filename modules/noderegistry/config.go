// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import "fmt"

// ModuleConfig holds optional configuration for the noderegistry module.
type ModuleConfig struct {
	EnableKnowledgeGraphSync bool `toml:"enable_knowledge_graph_sync" json:"enable_knowledge_graph_sync,omitempty"`
	EnableAtomicSync         bool `toml:"enable_atomic_sync" json:"enable_atomic_sync,omitempty"`

	// TopologyProvider makes the registry the tenant's topology source. Empty
	// (the default): consumers pick their own source, slurm then nautobot.
	// "per_node": every node is its own domain and rack, for clusters with no
	// topology source (e.g. RTX PRO 6000). Explicit only, never a fallback:
	// a tenant with broken slurm/nautobot config must fail to load, not
	// quietly screen with single-node grouping.
	TopologyProvider string `toml:"topology_provider,omitempty" json:"topology_provider,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	if mc.TopologyProvider != "" && mc.TopologyProvider != TopologyProviderPerNode {
		return fmt.Errorf("invalid topology_provider %q: must be empty or %q", mc.TopologyProvider, TopologyProviderPerNode)
	}
	return nil
}

// AutoLoad marks noderegistry as present on every tenant: ssh, slurm and
// most hardware modules load it as a hard dependency, and its table only
// tunes it.
func (ModuleConfig) AutoLoad() bool { return true }
