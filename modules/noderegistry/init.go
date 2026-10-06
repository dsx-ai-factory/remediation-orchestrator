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

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor("noderegistry", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Node Registry Module",
			Description: "Node registry sync behavior",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:       "noderegistry-enable-knowledge-graph-sync",
								JSONPath: "enable_knowledge_graph_sync",
								Label:    "Enable Knowledge Graph Sync",
								Type:     "checkbox",
								HelpText: "Sync node registry facts to the knowledge graph",
							},
							{
								ID:       "noderegistry-enable-atomic-sync",
								JSONPath: "enable_atomic_sync",
								Label:    "Enable Atomic Sync",
								Type:     "checkbox",
								HelpText: "Buffer batches in a Temporal session and commit them in a single transaction",
							},
						}},
					},
				},
			},
		},
	})
}
