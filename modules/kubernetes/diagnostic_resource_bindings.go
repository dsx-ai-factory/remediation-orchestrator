// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func (m *Module) addDiagnosticResourceFunctions(members scriptrt.StarDict) {
	m.addDiagnosticExportFunctions(members)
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
			return map[string]any{"events": page.Items, "continue_token": page.ContinueToken, "resource_version": page.ResourceVersion}, nil
		},
	)
}
