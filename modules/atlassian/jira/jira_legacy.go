// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jira

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// LegacyNamespace provides the jira.legacy namespace for standard Jira Cloud / on-prem instances.
// Use jira.sm.legacy instead when talking to a Jira Service Management server.
type LegacyNamespace struct {
	session *scriptrt.Session
}

func (ln *LegacyNamespace) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"open": scriptrt.MakeStarFn(
			"Open a standard Jira connection with jirasm-compatible interface. DEPRECATED: Use jira.open() for new code.",
			[]scriptrt.Param{
				{Name: "name", Doc: "The connection name configured in the jira module."},
				{Name: "project_key", Doc: "Jira project key (e.g. \"DEMO\"). Prepended to all create_request and query_requests calls."},
				{Name: "issue_type_name", Doc: "Jira issue type name (e.g. \"Story\"). Prepended as a default to create_request calls only."},
				{Name: "default_create_fields", Doc: "Additional default fields for create_request(). Merged with project_key and issue_type_name; explicit fields= override these.", Optional: true, Default: map[string]any{}},
				{Name: "default_query_fields", Doc: "Additional JQL fields prepended to query_requests(). Merged with project_key only.", Optional: true, Default: map[string]any{}},
			},
			[]scriptrt.Return{
				{Name: "connection", Doc: "A connection with jirasm-compatible methods."},
			},
			func(t *starlark.Thread, name, projectKey, issueTypeName string, defaultCreateFields, defaultQueryFields map[string]any) (*ServiceManagementLegacyConnection, error) {
				effectiveCreate := make(map[string]any, len(defaultCreateFields)+2)
				for k, v := range defaultCreateFields {
					effectiveCreate[k] = v
				}
				effectiveCreate["project"] = projectKey
				effectiveCreate["issuetype"] = issueTypeName

				effectiveQuery := make(map[string]any, len(defaultQueryFields)+1)
				for k, v := range defaultQueryFields {
					effectiveQuery[k] = v
				}
				effectiveQuery["project"] = projectKey

				return &ServiceManagementLegacyConnection{
					conn:                &Connection{Name: name, session: ln.session},
					defaultCreateFields: effectiveCreate,
					defaultQueryFields:  effectiveQuery,
				}, nil
			},
			scriptrt.AllowDuringValidation(),
		),
	}
}
