// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jql

import (
	"strings"
	"testing"
	"time"
)

func TestQueryComplexity(t *testing.T) {
	source := newMockFieldSource()
	source.fields["project"] = "TEST"
	literal := strings.Repeat("!(NOT AND OR ", 101)
	source.fields["summary"] = literal
	const clause = `project = "TEST"`
	for _, tc := range []struct {
		name, query, extra string
	}{
		{"symbol", strings.Repeat("!", maxBooleanOperators) + clause, "!"},
		{"keyword", strings.Repeat("NOT ", maxBooleanOperators) + clause, "NOT "},
		{"mixed", strings.Repeat("! (nOt ", maxBooleanOperators/2) + clause + strings.Repeat(")", maxBooleanOperators/2), "!"},
		{"conjunction", strings.Repeat(clause+" AND ", maxBooleanOperators) + clause, clause + " OR "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q, err := Parse(tc.query)
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := q.Match(source); err != nil || !ok {
				t.Fatalf("Match at limit = %v, %v", ok, err)
			}
			if _, err := Parse(tc.extra + tc.query); err == nil || !strings.Contains(err.Error(), "boolean operators") {
				t.Fatalf("expected operator limit error, got %v", err)
			}
		})
	}

	grouped := strings.Repeat("(", maxParenDepth) + clause + strings.Repeat(")", maxParenDepth)
	if _, err := Parse(grouped); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("(" + grouped + ")"); err == nil || !strings.Contains(err.Error(), "nested parentheses") {
		t.Fatalf("expected nesting limit error, got %v", err)
	}

	q, err := Parse(`summary = "` + literal + `" AND summary = '` + literal + `' AND project != OTHER AND summary !~ missing AND project NOT IN (OTHER)`)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := q.Match(source); err != nil || !ok {
		t.Fatalf("Match with quoted operators and comparisons = %v, %v", ok, err)
	}
}

// TestBasicParsing tests that simple queries parse without errors
func TestBasicParsing(t *testing.T) {
	tests := []struct {
		name    string
		jql     string
		wantErr bool
	}{
		{
			name:    "simple equality",
			jql:     `project = "TEST"`,
			wantErr: false,
		},
		{
			name:    "AND operator",
			jql:     `project = "TEST" AND status = "Open"`,
			wantErr: false,
		},
		{
			name:    "OR operator",
			jql:     `status = "Open" OR status = "Closed"`,
			wantErr: false,
		},
		{
			name:    "NOT operator",
			jql:     `NOT status = "Closed"`,
			wantErr: false,
		},
		{
			name:    "parentheses",
			jql:     `(project = "TEST" AND status = "Open") OR assignee = "user1"`,
			wantErr: false,
		},
		{
			name:    "greater than",
			jql:     `priority > 3`,
			wantErr: false,
		},
		{
			name:    "less than",
			jql:     `priority < 5`,
			wantErr: false,
		},
		{
			name:    "greater than or equal",
			jql:     `priority >= 2`,
			wantErr: false,
		},
		{
			name:    "less than or equal",
			jql:     `priority <= 4`,
			wantErr: false,
		},
		{
			name:    "contains",
			jql:     `summary ~ "bug"`,
			wantErr: false,
		},
		{
			name:    "IN operator",
			jql:     `status IN ("Open", "In Progress", "Done")`,
			wantErr: false,
		},
		{
			name:    "IS EMPTY",
			jql:     `assignee IS EMPTY`,
			wantErr: false,
		},
		{
			name:    "IS NOT EMPTY",
			jql:     `assignee IS NOT EMPTY`,
			wantErr: false,
		},
		{
			name:    "CHANGED operator",
			jql:     `status CHANGED`,
			wantErr: false,
		},
		{
			name:    "WAS operator",
			jql:     `status WAS "In Progress"`,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Compile[*mockFieldSource](tt.jql, nil)
			if (err != nil) != tt.wantErr {
				t.Errorf("Compile() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestBooleanLogic tests AND, OR, NOT operators
func TestBooleanLogic(t *testing.T) {
	tests := []struct {
		name   string
		jql    string
		fields map[string]any
		want   bool
	}{
		{
			name: "simple AND - both true",
			jql:  `project = "TEST" AND status = "Open"`,
			fields: map[string]any{
				"project": "TEST",
				"status":  "Open",
			},
			want: true,
		},
		{
			name: "simple AND - one false",
			jql:  `project = "TEST" AND status = "Open"`,
			fields: map[string]any{
				"project": "TEST",
				"status":  "Closed",
			},
			want: false,
		},
		{
			name: "simple OR - one true",
			jql:  `status = "Open" OR status = "Closed"`,
			fields: map[string]any{
				"status": "Open",
			},
			want: true,
		},
		{
			name: "simple OR - both false",
			jql:  `status = "Open" OR status = "Closed"`,
			fields: map[string]any{
				"status": "In Progress",
			},
			want: false,
		},
		{
			name: "NOT operator - true",
			jql:  `NOT status = "Closed"`,
			fields: map[string]any{
				"status": "Open",
			},
			want: true,
		},
		{
			name: "NOT operator - false",
			jql:  `NOT status = "Closed"`,
			fields: map[string]any{
				"status": "Closed",
			},
			want: false,
		},
		{
			name: "complex expression with parentheses",
			jql:  `(project = "TEST" AND status = "Open") OR assignee = "user1"`,
			fields: map[string]any{
				"project":  "OTHER",
				"status":   "Closed",
				"assignee": "user1",
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := Compile[*mockFieldSource](tt.jql, nil)
			if err != nil {
				t.Fatalf("Compile() error = %v", err)
			}

			fs := newMockFieldSource()
			fs.fields = tt.fields

			got, err := query.Match(fs)
			if err != nil {
				t.Fatalf("Match() error = %v", err)
			}

			if got != tt.want {
				t.Errorf("Match() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestComparisonOperators tests >, <, >=, <=
func TestComparisonOperators(t *testing.T) {
	tests := []struct {
		name   string
		jql    string
		fields map[string]any
		want   bool
	}{
		{
			name: "greater than - true",
			jql:  `priority > 2`,
			fields: map[string]any{
				"priority": 3.0,
			},
			want: true,
		},
		{
			name: "greater than - false",
			jql:  `priority > 2`,
			fields: map[string]any{
				"priority": 2.0,
			},
			want: false,
		},
		{
			name: "less than - true",
			jql:  `priority < 5`,
			fields: map[string]any{
				"priority": 3.0,
			},
			want: true,
		},
		{
			name: "greater than or equal - equal",
			jql:  `priority >= 3`,
			fields: map[string]any{
				"priority": 3.0,
			},
			want: true,
		},
		{
			name: "less than or equal - equal",
			jql:  `priority <= 3`,
			fields: map[string]any{
				"priority": 3.0,
			},
			want: true,
		},
		{
			name: "string comparison",
			jql:  `summary > "aaa"`,
			fields: map[string]any{
				"summary": "zzz",
			},
			want: true,
		},
		{
			name: "date comparison",
			jql:  `created > "2024-01-01"`,
			fields: map[string]any{
				"created": time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC),
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := Compile[*mockFieldSource](tt.jql, nil)
			if err != nil {
				t.Fatalf("Compile() error = %v", err)
			}

			fs := newMockFieldSource()
			fs.fields = tt.fields

			got, err := query.Match(fs)
			if err != nil {
				t.Fatalf("Match() error = %v", err)
			}

			if got != tt.want {
				t.Errorf("Match() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestStringOperators tests CONTAINS, IN
func TestStringOperators(t *testing.T) {
	tests := []struct {
		name   string
		jql    string
		fields map[string]any
		want   bool
	}{
		{
			name: "contains - found",
			jql:  `summary ~ "bug"`,
			fields: map[string]any{
				"summary": "This is a bug report",
			},
			want: true,
		},
		{
			name: "contains - not found",
			jql:  `summary ~ "bug"`,
			fields: map[string]any{
				"summary": "This is a feature request",
			},
			want: false,
		},
		{
			name: "IN operator - match",
			jql:  `status IN ("Open", "In Progress")`,
			fields: map[string]any{
				"status": "Open",
			},
			want: true,
		},
		{
			name: "IN operator - no match",
			jql:  `status IN ("Open", "In Progress")`,
			fields: map[string]any{
				"status": "Closed",
			},
			want: false,
		},
		{
			name: "IS EMPTY - true",
			jql:  `assignee IS EMPTY`,
			fields: map[string]any{
				"assignee": "",
			},
			want: true,
		},
		{
			name: "IS EMPTY - false",
			jql:  `assignee IS EMPTY`,
			fields: map[string]any{
				"assignee": "user1",
			},
			want: false,
		},
		{
			name: "IS NOT EMPTY - true",
			jql:  `assignee IS NOT EMPTY`,
			fields: map[string]any{
				"assignee": "user1",
			},
			want: true,
		},
		{
			name: "IS NOT EMPTY - false",
			jql:  `assignee IS NOT EMPTY`,
			fields: map[string]any{
				"assignee": "",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := Compile[*mockFieldSource](tt.jql, nil)
			if err != nil {
				t.Fatalf("Compile() error = %v", err)
			}

			fs := newMockFieldSource()
			fs.fields = tt.fields

			got, err := query.Match(fs)
			if err != nil {
				t.Fatalf("Match() error = %v", err)
			}

			if got != tt.want {
				t.Errorf("Match() = %v, want %v", got, tt.want)
			}
		})
	}
}
