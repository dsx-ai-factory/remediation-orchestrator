// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import "github.com/dsx-ai-factory/remediation-orchestrator/modules/history"

// getTicketPrefixURLMap builds a map of ticket prefixes to their URL configurations
func getTicketPrefixURLMap(mc *ModuleConfig) map[string]history.TicketSettings {
	ticketMap := make(map[string]history.TicketSettings)

	// Add Jira projects
	for _, project := range mc.JiraIssueProjects {
		ticketMap[project] = history.TicketSettings{
			Prefix:     project,
			BaseURL:    mc.JiraIssueBaseURL,
			IsProvider: false,
		}
	}

	// Add provider issues
	if mc.ProviderIssuePrefix != "" {
		ticketMap[mc.ProviderIssuePrefix] = history.TicketSettings{
			Prefix:     mc.ProviderIssuePrefix,
			BaseURL:    mc.ProviderIssueBaseURL,
			IsProvider: true,
		}
	}

	return ticketMap
}
