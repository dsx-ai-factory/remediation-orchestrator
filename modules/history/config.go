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

type ModuleConfig struct {
	ProviderIssueBaseURL string   `toml:"provider_issue_base_url" json:"provider_issue_base_url,omitempty"`
	ProviderIssuePrefix  string   `toml:"provider_issue_prefix" json:"provider_issue_prefix,omitempty"`
	JiraIssueBaseURL     string   `toml:"jira_issue_base_url" json:"jira_issue_base_url,omitempty"`
	JiraIssueProjects    []string `toml:"jira_issue_projects" json:"jira_issue_projects,omitempty"`
}

func (mc ModuleConfig) Validate() error {
	return nil
}
