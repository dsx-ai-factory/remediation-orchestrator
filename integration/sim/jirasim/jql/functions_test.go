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

// TestBuiltinFunctions tests currentUser(), now(), startOfDay(), endOfDay()
func TestBuiltinFunctions(t *testing.T) {
	testTime := time.Date(2024, 6, 15, 14, 30, 45, 0, time.UTC)
	ctx := &Context{
		CurrentUser:  "testuser",
		CurrentTime:  testTime,
		TimeLocation: time.UTC,
	}
	funcMap := BuildFunctionMap(ctx)

	tests := []struct {
		name   string
		jql    string
		fields map[string]any
		want   bool
	}{
		{
			name: "currentUser - match",
			jql:  `assignee = currentUser()`,
			fields: map[string]any{
				"assignee": "testuser",
			},
			want: true,
		},
		{
			name: "currentUser - no match",
			jql:  `assignee = currentUser()`,
			fields: map[string]any{
				"assignee": "otheruser",
			},
			want: false,
		},
		{
			name: "now - date comparison",
			jql:  `created < now()`,
			fields: map[string]any{
				"created": time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "now - future date",
			jql:  `created > now()`,
			fields: map[string]any{
				"created": time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "startOfDay - comparison",
			jql:  `created >= startOfDay()`,
			fields: map[string]any{
				"created": time.Date(2024, 6, 15, 10, 0, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "startOfDay - before start",
			jql:  `created >= startOfDay()`,
			fields: map[string]any{
				"created": time.Date(2024, 6, 14, 23, 59, 59, 0, time.UTC),
			},
			want: false,
		},
		{
			name: "endOfDay - comparison",
			jql:  `created <= endOfDay()`,
			fields: map[string]any{
				"created": time.Date(2024, 6, 15, 20, 0, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "endOfDay - after end",
			jql:  `created <= endOfDay()`,
			fields: map[string]any{
				"created": time.Date(2024, 6, 16, 0, 0, 1, 0, time.UTC),
			},
			want: false,
		},
		{
			name: "combined functions in AND",
			jql:  `assignee = currentUser() AND created >= startOfDay()`,
			fields: map[string]any{
				"assignee": "testuser",
				"created":  time.Date(2024, 6, 15, 10, 0, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "combined functions in OR",
			jql:  `assignee = currentUser() OR updated >= now()`,
			fields: map[string]any{
				"assignee": "otheruser",
				"updated":  time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := Compile[*mockFieldSource](tt.jql, funcMap)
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

// TestFunctionErrors tests that functions validate their arguments
func TestFunctionErrors(t *testing.T) {
	ctx := DefaultContext()
	funcMap := BuildFunctionMap(ctx)

	tests := []struct {
		name    string
		jql     string
		wantErr bool
	}{
		{
			name:    "currentUser with args - should fail",
			jql:     `assignee = currentUser("extra")`,
			wantErr: true,
		},
		{
			name:    "now with args - should fail",
			jql:     `created < now("extra")`,
			wantErr: true,
		},
		{
			name:    "valid functions - should pass",
			jql:     `assignee = currentUser() AND created < now()`,
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Compile[*mockFieldSource](tt.jql, funcMap)
			if (err != nil) != tt.wantErr {
				t.Errorf("Compile() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestFunctionInIN tests functions used in IN clauses
func TestFunctionInIN(t *testing.T) {
	ctx := &Context{
		CurrentUser:  "user1",
		CurrentTime:  time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC),
		TimeLocation: time.UTC,
	}
	funcMap := BuildFunctionMap(ctx)

	tests := []struct {
		name   string
		jql    string
		fields map[string]any
		want   bool
	}{
		{
			name: "IN with currentUser",
			jql:  `assignee IN (currentUser(), "user2")`,
			fields: map[string]any{
				"assignee": "user1",
			},
			want: true,
		},
		{
			name: "IN with currentUser - match second",
			jql:  `assignee IN ("user2", currentUser())`,
			fields: map[string]any{
				"assignee": "user1",
			},
			want: true,
		},
		{
			name: "IN with currentUser - no match",
			jql:  `assignee IN (currentUser(), "user2")`,
			fields: map[string]any{
				"assignee": "user3",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, err := Compile[*mockFieldSource](tt.jql, funcMap)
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
