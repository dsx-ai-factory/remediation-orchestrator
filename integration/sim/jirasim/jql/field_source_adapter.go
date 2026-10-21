// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package jql

import (
	"fmt"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/atlassian"
)

// IssueData provides access to issue field values and changelog
type IssueData interface {
	GetField(fieldName string) interface{}
	GetFieldChangelog(fieldName string) []ChangelogEntry
}

// ChangelogEntry represents a single changelog entry for a field
type ChangelogEntry struct {
	FromValue string
	ToValue   string
	Author    string
}

// IssueFieldSourceAdapter adapts jirasim's IssueData to jql2's FieldSource interface
type IssueFieldSourceAdapter struct {
	issueData   IssueData
	rawFieldMap map[string]interface{} // Direct access to issue.Fields for project key extraction
}

// NewIssueFieldSourceAdapter creates an adapter from jirasim's IssueData
func NewIssueFieldSourceAdapter(issueData IssueData) *IssueFieldSourceAdapter {
	return &IssueFieldSourceAdapter{
		issueData:   issueData,
		rawFieldMap: nil, // Will be set if we need raw access
	}
}

// NewIssueFieldSourceAdapterWithRawFields creates an adapter with access to raw Fields map
// This is needed to extract project keys correctly (since GetField returns project name)
func NewIssueFieldSourceAdapterWithRawFields(issueData IssueData, rawFields map[string]interface{}) *IssueFieldSourceAdapter {
	return &IssueFieldSourceAdapter{
		issueData:   issueData,
		rawFieldMap: rawFields,
	}
}

// FieldValue implements FieldSource - returns the field value with proper type conversion
func (a *IssueFieldSourceAdapter) FieldValue(fieldName string) (any, error) {
	value := a.issueData.GetField(fieldName)

	// Special handling for project field: JQL matches against KEY, not NAME
	// The old field_source.normalizeFieldValue returns the name for project objects
	// So we need to extract the key from the raw Fields map
	normalizedName := strings.ToLower(strings.TrimSpace(fieldName))
	if normalizedName == "project" && a.rawFieldMap != nil {
		if projectObj, ok := a.rawFieldMap["project"]; ok {
			if projectMap, ok := projectObj.(map[string]interface{}); ok {
				if key, ok := projectMap["key"].(string); ok {
					return key, nil
				}
			}
		}
	}

	// Convert to appropriate types that jql2 expects
	// The old field_source.go already normalizes complex types to simple ones
	// We just need to ensure numbers are float64
	switch v := value.(type) {
	case int:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case float32:
		return float64(v), nil
	default:
		return v, nil
	}
}

// FieldHistory implements FieldSource - converts changelog to FieldHistory
func (a *IssueFieldSourceAdapter) FieldHistory(fieldName string) (FieldHistory, error) {
	changelog := a.issueData.GetFieldChangelog(fieldName)

	// Convert old changelog format to new FieldHistory format
	// Note: Old changelog doesn't have timestamps, so we use synthetic ones
	// based on the order (older changes get earlier timestamps)
	history := make(FieldHistory, 0, len(changelog))

	// Use a base time and increment for each entry
	// This allows WAS/CHANGED queries to work even without real timestamps
	baseTime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

	for i, entry := range changelog {
		// Each entry gets a timestamp 1 hour after the previous
		eventTime := baseTime.Add(time.Duration(i) * time.Hour)

		// Convert the ToValue string to the appropriate type
		value, err := coerceChangelogValue(entry.ToValue)
		if err != nil {
			// If coercion fails, use the string value
			value = entry.ToValue
		}

		history = append(history, FieldEvent{
			Value: value,
			At:    eventTime,
			By:    entry.Author,
		})
	}

	return history, nil
}

// coerceChangelogValue attempts to convert a string changelog value to its proper type
func coerceChangelogValue(value string) (any, error) {
	if value == "" {
		return "", nil
	}

	// Try to convert to number
	if num, err := atlassian.CoerceToNumber(value); err == nil {
		return num, nil
	}

	// Try to convert to datetime
	if dt, err := atlassian.CoerceToDateTime(value); err == nil {
		return dt, nil
	}

	// Try to convert to boolean
	if value == "true" || value == "false" {
		return value == "true", nil
	}

	// Keep as string
	return value, nil
}

// MatchIssue is a convenience function to check if an issue matches a JQL query
func MatchIssue(query Query[FieldSource], issueData IssueData) (bool, error) {
	adapter := NewIssueFieldSourceAdapter(issueData)
	return query.Match(adapter)
}

// ParseForJirasim parses JQL and returns a query ready for jirasim issues
// Uses default context (no current user set)
func ParseForJirasim(jqlStr string) (Query[FieldSource], error) {
	return Parse(jqlStr)
}

// ParseForJirasimWithUser parses JQL with a specific current user for currentUser() function
func ParseForJirasimWithUser(jqlStr string, username string) (Query[FieldSource], error) {
	ctx := &Context{
		CurrentUser:  username,
		CurrentTime:  time.Now(),
		TimeLocation: time.UTC,
	}
	return ParseWithContext(jqlStr, ctx)
}

// ParseForJirasimWithContext parses JQL with full context control
func ParseForJirasimWithContext(jqlStr string, ctx *Context) (Query[FieldSource], error) {
	return ParseWithContext(jqlStr, ctx)
}

// FilterIssues is a convenience function to filter a slice of issues using JQL
// This can be used directly by jirasim without needing to understand the adapter pattern
func FilterIssues(jqlStr string, issues []IssueData, username string) ([]IssueData, error) {
	if jqlStr == "" {
		return issues, nil
	}

	// Parse with username context
	query, err := ParseForJirasimWithUser(jqlStr, username)
	if err != nil {
		return nil, fmt.Errorf("failed to parse JQL: %w", err)
	}

	// Filter issues
	var filtered []IssueData
	for _, issue := range issues {
		matches, err := MatchIssue(query, issue)
		if err != nil {
			return nil, fmt.Errorf("failed to match issue: %w", err)
		}
		if matches {
			filtered = append(filtered, issue)
		}
	}

	return filtered, nil
}
