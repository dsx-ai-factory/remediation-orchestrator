// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

// ModuleConfig holds optional configuration for the noderegistry module.
type ModuleConfig struct {
	EnableKnowledgeGraphSync bool `toml:"enable_knowledge_graph_sync" json:"enable_knowledge_graph_sync,omitempty"`
	EnableAtomicSync         bool `toml:"enable_atomic_sync" json:"enable_atomic_sync,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	return nil
}
