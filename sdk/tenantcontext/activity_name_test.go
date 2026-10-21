// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantcontext

import (
	"testing"
)

func TestFormatActivityName(t *testing.T) {
	testCases := []struct {
		name         string
		tenantUUID   string
		moduleName   string
		activityName string
		want         string
	}{
		{
			name:         "tenant-scoped activity name",
			tenantUUID:   "550e8400-e29b-41d4-a716-446655440000",
			moduleName:   "ssh",
			activityName: "execute",
			want:         "tenant:550e8400-e29b-41d4-a716-446655440000/ssh/execute",
		},
		{
			name:         "legacy format with empty tenant UUID",
			tenantUUID:   "",
			moduleName:   "ssh",
			activityName: "execute",
			want:         "ssh/execute",
		},
		{
			name:         "different module and activity",
			tenantUUID:   "12345678-1234-1234-1234-123456789012",
			moduleName:   "noderegistry",
			activityName: "get_node_by_hostname",
			want:         "tenant:12345678-1234-1234-1234-123456789012/noderegistry/get_node_by_hostname",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatActivityName(tc.tenantUUID, tc.moduleName, tc.activityName)
			if got != tc.want {
				t.Errorf("FormatActivityName(%q, %q, %q) = %q, want %q",
					tc.tenantUUID, tc.moduleName, tc.activityName, got, tc.want)
			}
		})
	}
}

func TestParseActivityName(t *testing.T) {
	testCases := []struct {
		name             string
		fullName         string
		wantTenantUUID   string
		wantModuleName   string
		wantActivityName string
		wantErr          bool
	}{
		{
			name:             "tenant-scoped activity name",
			fullName:         "tenant:550e8400-e29b-41d4-a716-446655440000/ssh/execute",
			wantTenantUUID:   "550e8400-e29b-41d4-a716-446655440000",
			wantModuleName:   "ssh",
			wantActivityName: "execute",
			wantErr:          false,
		},
		{
			name:             "legacy format without tenant prefix",
			fullName:         "ssh/execute",
			wantTenantUUID:   "",
			wantModuleName:   "ssh",
			wantActivityName: "execute",
			wantErr:          false,
		},
		{
			name:             "activity name with multiple slashes in legacy format",
			fullName:         "noderegistry/get_node_by_hostname",
			wantTenantUUID:   "",
			wantModuleName:   "noderegistry",
			wantActivityName: "get_node_by_hostname",
			wantErr:          false,
		},
		{
			name:     "invalid format - no slash",
			fullName: "invalid",
			wantErr:  true,
		},
		{
			name:     "invalid tenant-scoped format - missing activity",
			fullName: "tenant:uuid/module",
			wantErr:  true,
		},
		{
			name:     "invalid tenant-scoped format - only tenant prefix",
			fullName: "tenant:uuid",
			wantErr:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			gotTenantUUID, gotModuleName, gotActivityName, err := ParseActivityName(tc.fullName)

			if tc.wantErr {
				if err == nil {
					t.Errorf("ParseActivityName(%q) expected error, got nil", tc.fullName)
				}
				return
			}

			if err != nil {
				t.Errorf("ParseActivityName(%q) unexpected error: %v", tc.fullName, err)
				return
			}

			if gotTenantUUID != tc.wantTenantUUID {
				t.Errorf("ParseActivityName(%q) tenantUUID = %q, want %q",
					tc.fullName, gotTenantUUID, tc.wantTenantUUID)
			}
			if gotModuleName != tc.wantModuleName {
				t.Errorf("ParseActivityName(%q) moduleName = %q, want %q",
					tc.fullName, gotModuleName, tc.wantModuleName)
			}
			if gotActivityName != tc.wantActivityName {
				t.Errorf("ParseActivityName(%q) activityName = %q, want %q",
					tc.fullName, gotActivityName, tc.wantActivityName)
			}
		})
	}
}

func TestIsTenantScoped(t *testing.T) {
	testCases := []struct {
		name     string
		fullName string
		want     bool
	}{
		{
			name:     "tenant-scoped activity name",
			fullName: "tenant:550e8400-e29b-41d4-a716-446655440000/ssh/execute",
			want:     true,
		},
		{
			name:     "legacy format without tenant prefix",
			fullName: "ssh/execute",
			want:     false,
		},
		{
			name:     "empty string",
			fullName: "",
			want:     false,
		},
		{
			name:     "just tenant prefix",
			fullName: "tenant:",
			want:     true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsTenantScoped(tc.fullName)
			if got != tc.want {
				t.Errorf("IsTenantScoped(%q) = %v, want %v", tc.fullName, got, tc.want)
			}
		})
	}
}

func TestRoundTrip(t *testing.T) {
	// Test that FormatActivityName and ParseActivityName are inverses of each other
	testCases := []struct {
		tenantUUID   string
		moduleName   string
		activityName string
	}{
		{"550e8400-e29b-41d4-a716-446655440000", "ssh", "execute"},
		{"12345678-1234-1234-1234-123456789012", "noderegistry", "get_node_by_hostname"},
		{"", "ssh", "execute"},
	}

	for _, tc := range testCases {
		t.Run(tc.moduleName+"/"+tc.activityName, func(t *testing.T) {
			formatted := FormatActivityName(tc.tenantUUID, tc.moduleName, tc.activityName)
			gotTenantUUID, gotModuleName, gotActivityName, err := ParseActivityName(formatted)
			if err != nil {
				t.Errorf("ParseActivityName(FormatActivityName(...)) error: %v", err)
				return
			}

			if gotTenantUUID != tc.tenantUUID {
				t.Errorf("round-trip tenantUUID = %q, want %q", gotTenantUUID, tc.tenantUUID)
			}
			if gotModuleName != tc.moduleName {
				t.Errorf("round-trip moduleName = %q, want %q", gotModuleName, tc.moduleName)
			}
			if gotActivityName != tc.activityName {
				t.Errorf("round-trip activityName = %q, want %q", gotActivityName, tc.activityName)
			}
		})
	}
}
