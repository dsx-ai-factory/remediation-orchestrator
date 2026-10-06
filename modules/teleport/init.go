// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package teleport

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor("teleport", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Teleport Module",
			Description: "Teleport identity-based connectivity and optional knowledge graph sync",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "teleport-identity-path",
								JSONPath:    "identity_path",
								Label:       "Identity Path",
								Type:        "text",
								Placeholder: "e.g. /etc/tbot/identity/identity",
								HelpText:    "Path to the Teleport identity file used to authenticate to the proxy",
								Required:    true,
							},
							{
								ID:          "teleport-proxy-address",
								JSONPath:    "proxy_address",
								Label:       "Proxy Address",
								Type:        "text",
								Placeholder: "e.g. teleport.example.com:443",
								HelpText:    "Teleport proxy address including port",
								Required:    true,
							},
						}},
					},
				},
				{
					Label: "Knowledge Graph Sync",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:       "teleport-enable-knowledge-graph-sync",
								JSONPath: "enable_knowledge_graph_sync",
								Label:    "Enable Knowledge Graph Sync",
								Type:     "checkbox",
								HelpText: "Periodically sync Teleport node state into the knowledge graph (requires labels or knowledge_graph_labels to be set via advanced config)",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "teleport-knowledge-graph-property-labels",
								JSONPath:    "knowledge_graph_property_labels",
								Label:       "Knowledge Graph Property Labels",
								Type:        "text_list",
								Placeholder: "e.g. cluster, environment, site",
								HelpText:    "Comma-separated allow-list of Teleport label keys promoted to knowledge graph properties (defaults apply when unset)",
							},
						}},
					},
				},
			},
		},
	})
}
