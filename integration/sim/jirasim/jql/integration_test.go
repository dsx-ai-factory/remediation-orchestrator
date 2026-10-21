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
	"testing"
	"time"
)

// mockIssueData implements IssueData for testing the adapter
type mockIssueData struct {
	fields    map[string]interface{}
	changelog map[string][]ChangelogEntry
}

func (m *mockIssueData) GetField(fieldName string) interface{} {
	return m.fields[fieldName]
}

func (m *mockIssueData) GetFieldChangelog(fieldName string) []ChangelogEntry {
	return m.changelog[fieldName]
}

// TestIssueFieldSourceAdapter tests the adapter with jirasim's IssueData
func TestIssueFieldSourceAdapter(t *testing.T) {
	tests := []struct {
		name      string
		jql       string
		issueData *mockIssueData
		username  string
		want      bool
	}{
		{
			name: "simple equality",
			jql:  `project = "TEST"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"project": "TEST",
				},
			},
			want: true,
		},
		{
			name: "AND operator",
			jql:  `project = "TEST" AND status = "Open"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"project": "TEST",
					"status":  "Open",
				},
			},
			want: true,
		},
		{
			name: "OR operator - first true",
			jql:  `status = "Open" OR status = "Closed"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"status": "Open",
				},
			},
			want: true,
		},
		{
			name: "numeric comparison",
			jql:  `priority > 3`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"priority": 5,
				},
			},
			want: true,
		},
		{
			name: "contains operator",
			jql:  `summary ~ "bug"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"summary": "This is a bug report",
				},
			},
			want: true,
		},
		{
			name: "IN operator",
			jql:  `status IN ("Open", "In Progress")`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"status": "Open",
				},
			},
			want: true,
		},
		{
			name: "currentUser function",
			jql:  `assignee = currentUser()`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"assignee": "john.doe",
				},
			},
			username: "john.doe",
			want:     true,
		},
		{
			name: "currentUser function - no match",
			jql:  `assignee = currentUser()`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"assignee": "jane.smith",
				},
			},
			username: "john.doe",
			want:     false,
		},
		{
			name: "now function",
			jql:  `created < now()`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"created": time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC),
				},
			},
			want: true,
		},
		{
			name: "complex expression with parentheses",
			jql:  `(project = "TEST" AND status = "Open") OR assignee = "john.doe"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"project":  "OTHER",
					"status":   "Closed",
					"assignee": "john.doe",
				},
			},
			want: true,
		},
		{
			name: "CHANGED operator",
			jql:  `status CHANGED`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"status": "Closed",
				},
				changelog: map[string][]ChangelogEntry{
					"status": {
						{FromValue: "Open", ToValue: "In Progress", Author: "user1"},
						{FromValue: "In Progress", ToValue: "Closed", Author: "user2"},
					},
				},
			},
			want: true,
		},
		{
			name: "WAS operator - match",
			jql:  `status WAS "In Progress"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"status": "Closed",
				},
				changelog: map[string][]ChangelogEntry{
					"status": {
						{FromValue: "Open", ToValue: "In Progress", Author: "user1"},
						{FromValue: "In Progress", ToValue: "Closed", Author: "user2"},
					},
				},
			},
			want: true,
		},
		{
			name: "WAS operator - no match",
			jql:  `status WAS "Resolved"`,
			issueData: &mockIssueData{
				fields: map[string]interface{}{
					"status": "Closed",
				},
				changelog: map[string][]ChangelogEntry{
					"status": {
						{FromValue: "Open", ToValue: "In Progress", Author: "user1"},
						{FromValue: "In Progress", ToValue: "Closed", Author: "user2"},
					},
				},
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse JQL with username if provided
			var query Query[FieldSource]
			var err error
			if tt.username != "" {
				query, err = ParseForJirasimWithUser(tt.jql, tt.username)
			} else {
				query, err = ParseForJirasim(tt.jql)
			}
			if err != nil {
				t.Fatalf("ParseForJirasim() error = %v", err)
			}

			// Test using the adapter
			matches, err := MatchIssue(query, tt.issueData)
			if err != nil {
				t.Fatalf("MatchIssue() error = %v", err)
			}

			if matches != tt.want {
				t.Errorf("MatchIssue() = %v, want %v", matches, tt.want)
			}
		})
	}
}

// TestFilterIssues tests the convenience FilterIssues function
func TestFilterIssues(t *testing.T) {
	issues := []IssueData{
		&mockIssueData{
			fields: map[string]interface{}{
				"project":  "TEST",
				"status":   "Open",
				"assignee": "john.doe",
			},
		},
		&mockIssueData{
			fields: map[string]interface{}{
				"project":  "TEST",
				"status":   "Closed",
				"assignee": "jane.smith",
			},
		},
		&mockIssueData{
			fields: map[string]interface{}{
				"project":  "OTHER",
				"status":   "Open",
				"assignee": "john.doe",
			},
		},
	}

	tests := []struct {
		name     string
		jql      string
		username string
		wantLen  int
	}{
		{
			name:    "filter by project",
			jql:     `project = "TEST"`,
			wantLen: 2,
		},
		{
			name:    "filter by status",
			jql:     `status = "Open"`,
			wantLen: 2,
		},
		{
			name:     "filter by current user",
			jql:      `assignee = currentUser()`,
			username: "john.doe",
			wantLen:  2,
		},
		{
			name:    "complex filter",
			jql:     `project = "TEST" AND status = "Open"`,
			wantLen: 1,
		},
		{
			name:    "no matches",
			jql:     `status = "Resolved"`,
			wantLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered, err := FilterIssues(tt.jql, issues, tt.username)
			if err != nil {
				t.Fatalf("FilterIssues() error = %v", err)
			}

			if len(filtered) != tt.wantLen {
				t.Errorf("FilterIssues() returned %d issues, want %d", len(filtered), tt.wantLen)
			}
		})
	}
}

// TestEmptyJQL tests that empty JQL returns all issues
func TestEmptyJQL(t *testing.T) {
	issues := []IssueData{
		&mockIssueData{fields: map[string]interface{}{"status": "Open"}},
		&mockIssueData{fields: map[string]interface{}{"status": "Closed"}},
	}

	filtered, err := FilterIssues("", issues, "")
	if err != nil {
		t.Fatalf("FilterIssues() error = %v", err)
	}

	if len(filtered) != len(issues) {
		t.Errorf("FilterIssues() with empty JQL returned %d issues, want %d", len(filtered), len(issues))
	}
}
