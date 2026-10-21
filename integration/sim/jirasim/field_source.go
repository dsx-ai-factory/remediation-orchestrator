// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jirasim

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/jirasim/jql"
)

// IssueFieldSource implements jql.IssueData for Jira issues
type IssueFieldSource struct {
	issue     *Issue
	simulator *JiraSimulator
}

// GetField returns the value of a field by name
func (ifs *IssueFieldSource) GetField(fieldName string) interface{} {
	fieldName = strings.ToLower(strings.TrimSpace(fieldName))

	// issuetype matches by either id or name in JQL; handle before the generic
	// path that collapses to a single value. Request Type only matches by name
	// on real Atlassian, so it is handled separately below.
	if fieldName == "type" || fieldName == "issuetype" || fieldName == "worktype" {
		if vals := idAndName(ifs.issue.Fields["issuetype"]); len(vals) > 0 {
			return vals
		}
	}
	if fieldName == "request type" || fieldName == "requesttype" {
		if m, ok := ifs.issue.Fields["Request Type"].(map[string]interface{}); ok {
			if name, ok := m["name"].(string); ok && name != "" {
				return name
			}
		}
	}

	// Handle direct field access
	if val, ok := ifs.issue.Fields[fieldName]; ok {
		return ifs.normalizeFieldValue(val)
	}

	// Try to find field by name or clause name
	ifs.simulator.mu.RLock()
	fields := ifs.simulator.fields
	ifs.simulator.mu.RUnlock()

	for _, field := range fields {
		// Check if field name matches
		if strings.EqualFold(field.Name, fieldName) {
			if val, ok := ifs.issue.Fields[field.ID]; ok {
				return ifs.normalizeFieldValue(val)
			}
		}

		// Check clause names
		for _, clauseName := range field.ClauseNames {
			if strings.EqualFold(clauseName, fieldName) {
				if val, ok := ifs.issue.Fields[field.ID]; ok {
					return ifs.normalizeFieldValue(val)
				}
			}
		}
	}

	// Special field mappings for work item key (issue key)
	// Supports both legacy "issue" terminology and new "workitem" terminology
	// See: https://support.atlassian.com/jira-service-management-cloud/docs/jql-fields/#Work-item-key
	switch fieldName {
	case "key", "issuekey", "issue", "workitem", "workitemkey":
		return ifs.issue.Key
	case "id", "issueid":
		return ifs.issue.ID
	case "type", "issuetype", "worktype":
		if val, ok := ifs.issue.Fields["issuetype"]; ok {
			return ifs.normalizeFieldValue(val)
		}
	case "statuscategory":
		// Atlassian JQL `statusCategory = "Done"` resolves against the
		// status's nested category. The category isn't a top-level issue
		// field, so the generic lookup above can't reach it.
		if statusVal, ok := ifs.issue.Fields["status"].(*Status); ok && statusVal.StatusCategory != nil {
			return statusVal.StatusCategory.Name
		}
	}

	return nil
}

// idAndName extracts the {id, name} pair from a Jira object field for the
// JQL evaluator's any-of equality. Real Jira's JQL accepts either form;
// returning both lets the evaluator match without the field source guessing.
func idAndName(val interface{}) []string {
	m, ok := val.(map[string]interface{})
	if !ok {
		return nil
	}
	var vals []string
	if id, ok := m["id"].(string); ok && id != "" {
		vals = append(vals, id)
	}
	if name, ok := m["name"].(string); ok && name != "" {
		vals = append(vals, name)
	}
	return vals
}

// normalizeFieldValue converts field values to comparable types
func (ifs *IssueFieldSource) normalizeFieldValue(val interface{}) interface{} {
	switch v := val.(type) {
	case *Status:
		return v.Name
	case map[string]interface{}:
		// Handle complex objects like project, issuetype, etc.
		if name, ok := v["name"].(string); ok {
			return name
		}
		if key, ok := v["key"].(string); ok {
			return key
		}
		return fmt.Sprint(v)
	case *User:
		return v.DisplayName
	case []interface{}:
		// Handle arrays - convert to comma-separated string for simple comparison
		var parts []string
		for _, item := range v {
			parts = append(parts, fmt.Sprint(item))
		}
		return strings.Join(parts, ",")
	default:
		return v
	}
}

// GetFieldChangelog returns the changelog entries for a specific field
func (ifs *IssueFieldSource) GetFieldChangelog(fieldName string) []jql.ChangelogEntry {
	fieldName = strings.ToLower(strings.TrimSpace(fieldName))

	ifs.simulator.mu.RLock()
	changelog := ifs.simulator.changelog[ifs.issue.Key]
	ifs.simulator.mu.RUnlock()

	var entries []jql.ChangelogEntry

	for _, entry := range changelog {
		for _, item := range entry.Items {
			// Check if this changelog item matches the field
			if strings.EqualFold(item.Field, fieldName) || strings.EqualFold(item.FieldID, fieldName) {
				author := ""
				if entry.Author != nil {
					author = entry.Author.DisplayName
				}

				entries = append(entries, jql.ChangelogEntry{
					FromValue: item.FromString,
					ToValue:   item.ToString,
					Author:    author,
				})
			}
		}
	}

	return entries
}

// newIssueFieldSource creates a new IssueFieldSource
func (s *JiraSimulator) newIssueFieldSource(issue *Issue) *IssueFieldSource {
	return &IssueFieldSource{
		issue:     issue,
		simulator: s,
	}
}
