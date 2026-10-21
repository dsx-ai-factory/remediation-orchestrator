// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct(ModuleName, func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		sig, err := modules.LoadDependency[*signalstore.Module](l, signalstore.ModuleName)
		if err != nil {
			return nil, err
		}
		m := infra.Maestro(w)
		return NewModule(cfg, infra.Runtime, w, sig, knowledge.New(infra.Pool), DefaultClientRegistry(), m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow)
	})
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var config ModuleConfig
			if err := json.Unmarshal(raw, &config); err != nil {
				return nil, err
			}
			return &config, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Firebird Module",
			Description: "Firebird bare-metal power operations and maintenance events",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "firebird-client-id",
								JSONPath:    "client_id",
								Label:       "Client ID",
								Type:        "text",
								Placeholder: "{env:FIREBIRD_CLIENT_ID}",
								HelpText:    "Firebird service-account client ID or placeholder",
								Required:    true,
							},
							{
								ID:          "firebird-client-secret",
								JSONPath:    "client_secret",
								Label:       "Client Secret",
								Type:        "text",
								Placeholder: "{env:FIREBIRD_CLIENT_SECRET}",
								HelpText:    "Firebird service-account client secret placeholder",
								Required:    true,
							},
						}},
					},
				},
				{
					Label: "Endpoints and Project",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "firebird-grpc-endpoint",
								JSONPath:    "grpc_endpoint",
								Label:       "gRPC Endpoint",
								Type:        "text",
								Placeholder: "{env:FIREBIRD_GRPC_ENDPOINT}",
								HelpText:    "HTTPS Firebird gRPC endpoint",
								Required:    true,
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "firebird-default-project",
								JSONPath:    "default_project",
								Label:       "Default Project",
								Type:        "text",
								Placeholder: defaultProject,
								HelpText:    "Default Firebird project name or ID",
							},
							{
								ID:          "firebird-hostname-tag",
								JSONPath:    "hostname_tag",
								Label:       "Hostname Tag",
								Type:        "text",
								Placeholder: "e.g. hostname",
								HelpText:    "Firebird tag containing the canonical hostname; omitted when unset",
							},
						}},
					},
				},
				{
					Label: "Reliability",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "firebird-request-timeout",
								JSONPath:    "request_timeout",
								Label:       "Request Timeout",
								Type:        "duration",
								Placeholder: defaultRequestTimeout.String(),
								HelpText:    "Per-RPC timeout; must be less than one minute",
							},
							{
								ID:          "firebird-operation-wait-timeout",
								JSONPath:    "operation_wait_timeout",
								Label:       "Operation Wait Timeout",
								Type:        "duration",
								Placeholder: defaultOperationTimeout.String(),
							},
							{
								ID:          "firebird-retry-count",
								JSONPath:    "retry_count",
								Label:       "Retry Count",
								Type:        "number",
								Placeholder: "5",
							},
						}},
					},
				},
				{
					Label: "Knowledge Graph Sync",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:       "firebird-enable-knowledge-graph-sync",
								JSONPath: "enable_knowledge_graph_sync",
								Label:    "Enable Knowledge Graph Sync",
								Type:     "checkbox",
								HelpText: "Sync a full tenant BM snapshot every five minutes",
							},
							{
								ID:          "firebird-knowledge-graph-tags",
								JSONPath:    "knowledge_graph_tags",
								Label:       "Allowlisted Tags",
								Type:        "text_list",
								Placeholder: "e.g. role, environment",
								HelpText:    "Only these Firebird tags are copied into the knowledge graph",
							},
						}},
					},
				},
			},
		},
	})
}
