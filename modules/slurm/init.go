// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func init() {
	modules.RegisterConstruct("slurm", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		commandMod, err := modules.LoadDependency[*command.Module](l, "command")
		if err != nil {
			return nil, err
		}
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		sshMod, err := modules.LoadDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		executeWorkflow := func(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
			return infra.MaestroCtx(ctx, w).ExecuteWorkflow(ctx, req)
		}
		executeFnForScript := func(ctx context.Context, scriptID uuid.UUID, fn *starlark.Function, args map[string]any) (*scriptrt.ExecuteHandle, error) {
			return infra.MaestroCtx(ctx, w).ExecuteFnForScript(ctx, scriptID, fn, args)
		}
		return NewModule(
			cfg,
			w,
			infra.Store,
			executeWorkflow,
			executeFnForScript,
			infra.Pool,
			historyMod, metricsMod, commandMod, nrMod,
			knowledge.New(infra.Pool),
			sshMod,
		)
	})
	modules.RegisterModuleDescriptor("slurm", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Slurm Module",
			Description: "Slurm cluster sync, scontrol, and reservation filtering",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "slurm-cluster-id",
								JSONPath:    "cluster_id",
								Label:       "Cluster ID",
								Type:        "text",
								Placeholder: "e.g. pdx-cluster-01",
								HelpText:    "Identifier of the Slurm cluster this tenant manages",
								Required:    true,
							},
							{
								ID:          "slurm-scontrol-node-tag",
								JSONPath:    "scontrol_node_tag",
								Label:       "Scontrol Node Tag",
								Type:        "text",
								Placeholder: "e.g. scontrol",
								HelpText:    "Node tag used to select nodes that can run scontrol",
								Required:    true,
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "slurm-sync-interval",
								JSONPath:    "sync_interval",
								Label:       "Sync Interval",
								Type:        "duration",
								Placeholder: "e.g. 5m",
								HelpText:    "How often to sync node state from Slurm (Go duration)",
								Required:    true,
							},
							{
								ID:          "slurm-breakfix-batch-size",
								JSONPath:    "breakfix_batch_size",
								Label:       "Breakfix Batch Size",
								Type:        "number",
								Placeholder: "e.g. 25",
								HelpText:    "Maximum number of nodes processed per breakfix batch (must be > 0)",
								Required:    true,
							},
						}},
					},
				},
				{
					Label: "Advanced",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:       "slurm-sync-enabled",
								JSONPath: "sync_enabled",
								Label:    "Sync Enabled",
								Type:     "checkbox",
								HelpText: "Enable the periodic Slurm node-state sync workflow",
							},
							{
								ID:          "slurm-exclude-from-sync-regex",
								JSONPath:    "exclude_from_sync_node_id_regex",
								Label:       "Exclude From Sync Regex",
								Type:        "text",
								Placeholder: "e.g. ^test-.*",
								HelpText:    "Regex of node IDs to exclude when populating the Slurm table",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:       "slurm-topology-enabled",
								JSONPath: "topology_enabled",
								Label:    "Topology Enabled",
								Type:     "checkbox",
								HelpText: "Sync the cluster topology in addition to node state",
							},
							{
								ID:          "slurm-topology-source",
								JSONPath:    "topology_source",
								Label:       "Topology Source",
								Type:        "text",
								Placeholder: TopologySourceSlurm,
								HelpText:    "slurm reads domains from the synced Slurm topology; rack_naming derives them from synced node names with the rack naming pattern. Use rack_naming when Slurm has no block topology.",
							},
							{
								ID:          "slurm-topology-name",
								JSONPath:    "topology_name",
								Label:       "Topology Name",
								Type:        "text",
								Placeholder: "e.g. batch",
								HelpText:    "Optional topology name passed to scontrol show topology; set this when the cluster defines multiple topologies",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:       "slurm-filter-available-by-reservation",
								JSONPath: "filter_available_nodes_by_reservation",
								Label:    "Filter Available Nodes By Reservation",
								Type:     "checkbox",
								HelpText: "Only treat nodes in allowed reservations as available",
							},
							{
								ID:          "slurm-allowed-reservations",
								JSONPath:    "allowed_reservations_for_available_nodes",
								Label:       "Allowed Reservations",
								Type:        "text_list",
								Placeholder: "e.g. res1, res2",
								HelpText:    "Comma-separated reservations that count as available when filtering is enabled",
							},
						}},
					},
				},
				{
					Label: "Breakfix Policies",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "slurm-breakfix-reservation",
								JSONPath:    "breakfix_policies.breakfix_reservation",
								Label:       "Breakfix Reservation",
								Type:        "text",
								Placeholder: "e.g. oos_triage_breakfix",
								HelpText:    "Reservation assigned to nodes while they undergo breakfix remediation",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "slurm-breakfix-allowed-ingest-reservations",
								JSONPath:    "breakfix_policies.allowed_ingest_reservations",
								Label:       "Allowed Ingest Reservations",
								Type:        "text_list",
								Placeholder: "e.g. res_1, res_2",
								HelpText:    "Reservations from which nodes may enter a breakfix workflow; nodes without a reservation are also allowed",
							},
						}},
					},
				},
				{
					Label: "Rack Naming",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "slurm-rack-node-id-pattern",
								JSONPath:    "rack_naming_pattern.node_id_pattern",
								Label:       "Node ID Pattern",
								Type:        "text",
								Placeholder: "e.g. (nvl72\\d+)-T(\\d+)",
								HelpText:    "Regular expression used to extract rack and node information from Slurm node IDs",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "slurm-rack-name-match-group",
								JSONPath:    "rack_naming_pattern.rack_name_match_group",
								Label:       "Rack Name Match Group",
								Type:        "number",
								Placeholder: "e.g. 1",
								HelpText:    "Capture group number containing the rack name",
							},
							{
								ID:          "slurm-rack-domain-name-match-group",
								JSONPath:    "rack_naming_pattern.domain_name_match_group",
								Label:       "Domain Name Match Group",
								Type:        "number",
								Placeholder: "e.g. 0",
								HelpText:    "Optional capture group number containing the domain name; leave blank for flat topologies",
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "slurm-rack-node-index-match-group",
								JSONPath:    "rack_naming_pattern.node_index_match_group",
								Label:       "Node Index Match Group",
								Type:        "number",
								Placeholder: "e.g. 2",
								HelpText:    "Capture group number containing the node index within the rack",
							},
							{
								ID:          "slurm-rack-nodes-per-rack",
								JSONPath:    "rack_naming_pattern.nodes_per_rack",
								Label:       "Nodes Per Rack",
								Type:        "number",
								Placeholder: "e.g. 18",
								HelpText:    "Expected number of nodes in each rack",
							},
						}},
					},
				},
			},
		},
	})
}
