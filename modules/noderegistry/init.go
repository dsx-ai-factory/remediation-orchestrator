// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// processSyncRunBuffers holds atomic-sync batches for every build in the
// process. Activity dispatch rebuilds a tenant's modules when the tenant's
// config version changes, so buffer_nodes and commit_buffered_nodes for one
// sync run can reach different builds and must find the same buffers.
// Entries are keyed by tenant and sync run, so tenants never read each
// other's batches.
var processSyncRunBuffers = NewSyncRunBuffers()

func init() {
	modules.RegisterConstruct("noderegistry", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		return NewModule(w, infra.Pool, metricsMod, infra.Store, knowledge.New(infra.Pool), cfg, infra.Config.ClusterID, processSyncRunBuffers, infra.TenantWorkflowExecutor)
	})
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
					Label: "Topology",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{ID: "noderegistry-topology-provider", JSONPath: "topology_provider", Label: "Topology Provider", Type: "text", Placeholder: `empty or "per_node"`, HelpText: "Leave blank when another module (slurm or nautobot) provides topology. Set to per_node to treat every node as its own domain and rack, for clusters with no topology source at all (e.g. single-node GPU architectures such as RTX PRO 6000). per_node is never a fallback: it only applies when set here."},
						}},
					},
				},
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
