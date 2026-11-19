// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func (m *Module) addDiagnosticResourceFunctions(members scriptrt.StarDict) {
	members["get_pod"] = scriptrt.MakeStarFn(
		"Read the complete Pod resource, including every container's spec and status, as a dict. Example: kubernetes.get_pod(kubernetes.tenant_pod_handle(\"default\", \"worker-pod\")). Requires get on pods. Fields are not redacted and are recorded in Temporal history; caller-side filtering cannot remove that record. Responses exceeding 256 KiB fail without truncating fields.",
		[]scriptrt.Param{{Name: "pod", Doc: "PodHandle selecting a pod in a configured cluster."}},
		[]scriptrt.Return{{Name: "pod", Doc: "Complete Kubernetes Pod dict, including metadata, spec and status."}},
		func(ctx workflow.Context, pod *PodHandle) (map[string]any, error) {
			if pod == nil {
				return nil, invalidDiagnosticArgs("pod is required")
			}
			if err := m.config.validateClusterAllowedInWorkflow(ctx, pod.Cluster); err != nil {
				return nil, err
			}
			result, err := m.getPodFn(ctx, getPodArgs{ClusterName: pod.Cluster, Namespace: pod.Namespace, PodName: pod.PodName}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return result.Object, nil
		},
	)
	members["list_pod_resources"] = scriptrt.MakeStarFn(
		"Read a bounded page of complete Pod resources for diagnostics using the tenant's single configured cluster. Unlike list_pods summaries, these dicts retain full specs and status. Example: kubernetes.list_pod_resources(node=\"worker-1\"). Requires list on pods in the selected scope. Fields are not redacted and are recorded in Temporal history; caller-side filtering cannot remove that record. Follow continue_token explicitly with unchanged filters.",
		[]scriptrt.Param{
			{Name: "namespace", Doc: "Namespace; empty lists pods across namespaces.", Optional: true, Default: ""},
			{Name: "node", Doc: "Only pods scheduled on this node; empty includes all nodes.", Optional: true, Default: ""},
			{Name: "label_selector", Doc: "Kubernetes label selector.", Optional: true, Default: ""},
			{Name: "limit", Doc: "Page size 1 through 200, default 50. Responses over 256 KiB fail; reduce the page size.", Optional: true, Default: defaultResourcePageSize},
			{Name: "continue_token", Doc: "Opaque token from the preceding page. Expired tokens fail; restart the list.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "page", Doc: "Dict containing pods (full Pod dicts), continue_token and resource_version."}},
		func(ctx workflow.Context, namespace, node, labelSelector string, limit int, continueToken string) (map[string]any, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			page, err := m.listPodResourcesFn(ctx, listPodResourcesArgs{ClusterName: cluster, Namespace: namespace, NodeName: node, LabelSelector: labelSelector, Limit: limit, ContinueToken: continueToken}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return diagnosticPageDict("pods", page), nil
		},
	)
	members["list_events"] = scriptrt.MakeStarFn(
		"Read a bounded page of core/v1 Kubernetes Events on the tenant's single configured cluster. Example: kubernetes.list_events(object_kind=\"Node\", object_name=\"worker-1\"). Requires list on events in the selected scope. Optional object filters are combined. Fields are not redacted and are recorded in Temporal history; caller-side filtering cannot remove that record. Expired events cannot be recovered. Follow continue_token explicitly with unchanged filters.",
		[]scriptrt.Param{
			{Name: "namespace", Doc: "Namespace; empty lists events across namespaces.", Optional: true, Default: ""},
			{Name: "object_name", Doc: "Filter by involvedObject.name.", Optional: true, Default: ""},
			{Name: "object_kind", Doc: "Filter by involvedObject.kind, such as Node or Pod.", Optional: true, Default: ""},
			{Name: "object_uid", Doc: "Filter by involvedObject.uid to distinguish resource instances.", Optional: true, Default: ""},
			{Name: "limit", Doc: "Page size 1 through 200, default 50. Responses over 256 KiB fail; reduce the page size.", Optional: true, Default: defaultResourcePageSize},
			{Name: "continue_token", Doc: "Opaque token from the preceding page. Expired tokens fail; restart the list.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "page", Doc: "Dict containing events (full Event dicts), continue_token and resource_version."}},
		func(ctx workflow.Context, namespace, objectName, objectKind, objectUID string, limit int, continueToken string) (map[string]any, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			page, err := m.listEventsFn(ctx, listEventsArgs{ClusterName: cluster, Namespace: namespace, ObjectName: objectName, ObjectKind: objectKind, ObjectUID: objectUID, Limit: limit, ContinueToken: continueToken}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return diagnosticPageDict("events", page), nil
		},
	)
	members["list_daemonsets"] = scriptrt.MakeStarFn(
		"Read a bounded page of complete apps/v1 DaemonSet resources, including pod templates, using the tenant's single configured cluster. Example: kubernetes.list_daemonsets(\"default\"). Requires list on daemonsets in the namespace. Fields are not redacted and are recorded in Temporal history; caller-side filtering cannot remove that record. Follow continue_token explicitly with unchanged filters.",
		[]scriptrt.Param{
			{Name: "namespace", Doc: "Required namespace containing the DaemonSets."},
			{Name: "label_selector", Doc: "Kubernetes label selector.", Optional: true, Default: ""},
			{Name: "limit", Doc: "Page size 1 through 200, default 50. Responses over 256 KiB fail; reduce the page size.", Optional: true, Default: defaultResourcePageSize},
			{Name: "continue_token", Doc: "Opaque token from the preceding page. Expired tokens fail; restart the list.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "page", Doc: "Dict containing daemonsets (full DaemonSet dicts), continue_token and resource_version."}},
		func(ctx workflow.Context, namespace, labelSelector string, limit int, continueToken string) (map[string]any, error) {
			cluster, err := m.tenantClusterName(ctx)
			if err != nil {
				return nil, err
			}
			page, err := m.listDaemonSetsFn(ctx, listDaemonSetsArgs{ClusterName: cluster, Namespace: namespace, LabelSelector: labelSelector, Limit: limit, ContinueToken: continueToken}).Get(ctx)
			if err != nil {
				return nil, err
			}
			return diagnosticPageDict("daemonsets", page), nil
		},
	)
}

func diagnosticPageDict(resource string, page *diagnosticPage) map[string]any {
	return map[string]any{resource: page.Items, "continue_token": page.ContinueToken, "resource_version": page.ResourceVersion}
}
