// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nebius

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("nebius", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return construct(cfg, l, infra, w)
	})
	modules.RegisterModuleDescriptor("nebius", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Nebius Module",
			Description: "Nebius cloud compute integration for instance lifecycle management and maintenance events.",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{{
							ID:          "nebius-private-key",
							JSONPath:    "PrivateKey",
							Label:       "Private Key",
							Type:        "text",
							Placeholder: "e.g. {env:NEBIUS_PRIVATE_KEY}",
							HelpText:    "PEM-encoded RSA private key. Replace newlines with \\n when using an environment variable.",
							Required:    true,
						}}},
						{Fields: []modules.FormField{{
							ID:          "nebius-public-key-id",
							JSONPath:    "PublicKeyId",
							Label:       "Public Key ID",
							Type:        "text",
							Placeholder: "e.g. publickey-##################",
							Required:    true,
						}}},
						{Fields: []modules.FormField{{
							ID:          "nebius-service-account-id",
							JSONPath:    "ServiceAccountId",
							Label:       "Service Account ID",
							Type:        "text",
							Placeholder: "e.g. serviceaccount-##################",
							Required:    true,
						}}},
						{Fields: []modules.FormField{{
							ID:          "nebius-tenant-id",
							JSONPath:    "TenantID",
							Label:       "Tenant ID",
							Type:        "text",
							Placeholder: "e.g. project-######################",
							HelpText:    "Nebius project ID.",
							Required:    true,
						}}},
						{Fields: []modules.FormField{{
							ID:          "nebius-domain",
							JSONPath:    "Domain",
							Label:       "Domain",
							Type:        "text",
							Placeholder: "Nebius API target, (hostname:port)",
							Required:    true,
						}}},
						{Fields: []modules.FormField{{
							ID:       "nebius-enable-knowledge-graph-sync",
							JSONPath: "EnableKnowledgeGraphSync",
							Label:    "Enable Knowledge Graph Sync",
							Type:     "checkbox",
							HelpText: "Periodically sync Nebius instance state into the knowledge graph.",
						}}},
					},
				},
			},
		},
	})
}

// construct builds the module for the loader. opts carry what the config
// rejects, such as an endpoint override, and only tests pass them.
func construct(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker, opts ...ModuleOption) (scriptrt.Module, error) {
	sig, err := modules.LoadDependency[*signalstore.Module](l, signalstore.ModuleName)
	if err != nil {
		return nil, err
	}
	m := infra.Maestro(w)
	return NewModule(cfg, infra.Store, infra.Runtime, w, sig, knowledge.New(infra.Pool), m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow, opts...)
}

// ConstructForTest returns the registered constructor with opts applied, for
// moduleloader.WithConstructorForTest.
func ConstructForTest(opts ...ModuleOption) func(*ModuleConfig, *modules.Loader, modules.Infra, worker.Worker) (scriptrt.Module, error) {
	return func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return construct(cfg, l, infra, w, opts...)
	}
}
