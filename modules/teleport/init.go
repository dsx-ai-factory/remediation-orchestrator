// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package teleport

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("teleport", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return NewModule(cfg, w, metricsMod, knowledge.New(infra.Pool))
	})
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
			Description: "Lists Teleport nodes for scripts and optionally syncs them into the knowledge graph",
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
								HelpText:    "Path to a Teleport identity file, such as one written by tbot. The module rereads it on every call, so renewals need no restart",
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
