// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

// getTicketPrefixURLMap builds a map of ticket prefixes to their URL configurations
func getTicketPrefixURLMap(mc *ModuleConfig) map[string]TicketSettings {
	ticketMap := make(map[string]TicketSettings)

	// Add Jira projects
	for _, project := range mc.JiraIssueProjects {
		ticketMap[project] = TicketSettings{
			Prefix:     project,
			BaseURL:    mc.JiraIssueBaseURL,
			IsProvider: false,
		}
	}

	// Add provider issues
	if mc.ProviderIssuePrefix != "" || mc.ProviderIssueBaseURL != "" {
		ticketMap[mc.ProviderIssuePrefix] = TicketSettings{
			Prefix:     mc.ProviderIssuePrefix,
			BaseURL:    mc.ProviderIssueBaseURL,
			IsProvider: true,
		}
	}

	return ticketMap
}
