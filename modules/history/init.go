// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package history

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor("history", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "History Module",
			Description: "Issue tracking links for provider and Jira tickets",
			FieldGroups: []modules.FormFieldGroup{
				{
					Label: "Provider Issues",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "history-provider-issue-base-url",
								JSONPath:    "provider_issue_base_url",
								Label:       "Provider Issue Base URL",
								Type:        "text",
								Placeholder: "e.g. https://provider.example.com/issues/",
								HelpText:    "Base URL for linking to provider issue tickets",
							},
							{
								ID:          "history-provider-issue-prefix",
								JSONPath:    "provider_issue_prefix",
								Label:       "Provider Issue Prefix",
								Type:        "text",
								Placeholder: "e.g. SDO-",
								HelpText:    "Prefix prepended to issue IDs when constructing links",
							},
						}},
					},
				},
				{
					Label: "Jira Issues",
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "history-jira-issue-base-url",
								JSONPath:    "jira_issue_base_url",
								Label:       "Jira Issue Base URL",
								Type:        "text",
								Placeholder: "e.g. https://jira.example.com/browse/",
								HelpText:    "Base URL for linking to Jira issue tickets",
							},
							{
								ID:          "history-jira-issue-projects",
								JSONPath:    "jira_issue_projects",
								Label:       "Jira Issue Projects",
								Type:        "text_list",
								Placeholder: "e.g. PROJ1, PROJ2",
								HelpText:    "Comma-separated list of Jira project keys to surface in node history",
							},
						}},
					},
				},
			},
		},
	})
}
