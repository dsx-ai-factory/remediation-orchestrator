// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package kubernetes

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Kubernetes Module",
			Description: "Kubernetes cluster connection and node sync settings. Pair with noderegistry and syncnoderegistry (populator = \"kubernetes\") to populate the Node Registry from cluster nodes.",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{ID: "k8s-kube-config-path", JSONPath: "kube_config_path", Label: "Kube Config Path", Type: "text", Placeholder: "e.g. /etc/maestro/kubeconfig", HelpText: "Path to the kubeconfig file for cluster authentication", Required: true},
							{ID: "k8s-sync-nodes-interval", JSONPath: "sync_nodes_interval", Label: "Sync Nodes Interval", Type: "text", Placeholder: "e.g. 5m", HelpText: "How often to sync node state from the cluster (Go duration)", Required: true},
						}},
						{Fields: []modules.FormField{
							{ID: "k8s-cr-status-polling-interval", JSONPath: "cr_status_polling_interval", Label: "CR Status Polling Interval", Type: "text", Placeholder: "e.g. 30s", HelpText: "How often to poll custom resource status (Go duration, optional)"},
							{ID: "k8s-domain-label-key", JSONPath: "domain_label_key", Label: "Domain Label Key", Type: "text", Placeholder: "e.g. nvidia.com/domain", HelpText: "Kubernetes node label key used to identify domains"},
						}},
						{Fields: []modules.FormField{
							{ID: "k8s-cluster-names", JSONPath: "cluster_names", Label: "Cluster Names", Type: "text_list", Placeholder: "e.g. alpha,beta", HelpText: "Optional kubeconfig context names to sync. Empty syncs all contexts."},
						}},
						{Fields: []modules.FormField{
							{ID: "k8s-idle-blocker-enabled", JSONPath: "idle_blocker_enabled", Label: "Idle Blocker Enabled", Type: "checkbox", HelpText: "When enabled, Remediation Orchestrator maintains idle-blocker pods on cluster nodes until explicitly released via delete_idle_blocker_pod. Release is keyed to the node's Kubernetes UID; sync does not recreate a released pod for that UID. A replacement node reusing the hostname but with a new UID is treated as newly ingested. Disabling stops reconciliation but does not remove existing pods."},
							{ID: "k8s-idle-blocker-namespace", JSONPath: "idle_blocker_namespace", Label: "Idle Blocker Namespace", Type: "text", Placeholder: "default", HelpText: "Optional. Defaults to \"default\". Overrides the default namespace for idle-blocker pods during sync auto-activation and when Starlark calls omit namespace."},
						}},
					},
				},
			},
		},
	})
}
