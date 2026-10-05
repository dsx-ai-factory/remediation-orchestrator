// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenant

import "testing"

func TestScopedID(t *testing.T) {
	baseID := "scriptnoderegistrypopulator-populate_noderegistry"
	tenantUUID := "fca2b581-02fc-40e1-b2df-711cd11a3044"

	tests := []struct {
		name       string
		tenantID   string
		tenantUUID string
		originalID string
		want       string
	}{
		{
			name:       "default tenant keeps existing id",
			tenantID:   DefaultTenantID,
			tenantUUID: DefaultTenantUUID.String(),
			want:       baseID,
		},
		{
			name:       "empty tenant uuid keeps existing id",
			tenantID:   "",
			tenantUUID: "",
			want:       baseID,
		},
		{
			name:       "tenant without uuid scopes by tenant id",
			tenantID:   "oci-hsg",
			tenantUUID: "",
			want:       "oci-hsg:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "non default tenant with default uuid scopes by tenant id",
			tenantID:   "oci-hsg",
			tenantUUID: DefaultTenantUUID.String(),
			want:       "oci-hsg:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "non default tenant includes id and uuid",
			tenantID:   "oci-hsg",
			tenantUUID: tenantUUID,
			want:       "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "missing tenant id still scopes by uuid",
			tenantID:   "",
			tenantUUID: tenantUUID,
			want:       "fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "uuid tenant id still scopes by uuid",
			tenantID:   tenantUUID,
			tenantUUID: tenantUUID,
			want:       "fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "already scoped with id and uuid is unchanged",
			tenantID:   "oci-hsg",
			tenantUUID: tenantUUID,
			originalID: "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
			want:       "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "already scoped with uuid is unchanged",
			tenantID:   "",
			tenantUUID: tenantUUID,
			originalID: "fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
			want:       "fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
		{
			name:       "already scoped with id and uuid is unchanged when only uuid is available",
			tenantID:   "",
			tenantUUID: tenantUUID,
			originalID: "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
			want:       "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			originalID := baseID
			if tc.originalID != "" {
				originalID = tc.originalID
			}
			got := ScopedID(tc.tenantID, tc.tenantUUID, originalID)
			if got != tc.want {
				t.Fatalf("ScopedID(%q, %q, %q) = %q, want %q", tc.tenantID, tc.tenantUUID, originalID, got, tc.want)
			}
		})
	}
}

func TestIDFromScopedID(t *testing.T) {
	tenantUUID := "fca2b581-02fc-40e1-b2df-711cd11a3044"
	tests := []struct {
		name       string
		scopedID   string
		tenantUUID string
		want       string
	}{
		{
			name:       "extracts human tenant id",
			scopedID:   "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:schedule_populate_node_registry-2026-05-20T08:30:00Z",
			tenantUUID: tenantUUID,
			want:       "oci-hsg",
		},
		{
			name:       "uuid-only scoped id has no human tenant id",
			scopedID:   "fca2b581-02fc-40e1-b2df-711cd11a3044:scriptnoderegistrypopulator-populate_noderegistry",
			tenantUUID: tenantUUID,
			want:       "",
		},
		{
			name:       "mismatched uuid returns empty",
			scopedID:   "oci-hsg:other-uuid:schedule_populate_node_registry",
			tenantUUID: tenantUUID,
			want:       "",
		},
		{
			name:       "empty uuid returns empty",
			scopedID:   "oci-hsg::schedule_populate_node_registry",
			tenantUUID: "",
			want:       "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IDFromScopedID(tc.scopedID, tc.tenantUUID)
			if got != tc.want {
				t.Fatalf("IDFromScopedID(%q, %q) = %q, want %q", tc.scopedID, tc.tenantUUID, got, tc.want)
			}
		})
	}
}

func TestOriginalIDFromScopedID(t *testing.T) {
	tenantUUID := "fca2b581-02fc-40e1-b2df-711cd11a3044"
	tests := []struct {
		name       string
		scopedID   string
		tenantUUID string
		want       string
		wantOK     bool
	}{
		{
			name:       "extracts original ID from canonical scope",
			scopedID:   "oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:schedule:populate-node-registry",
			tenantUUID: tenantUUID,
			want:       "schedule:populate-node-registry",
			wantOK:     true,
		},
		{
			name:       "extracts original ID from UUID-only scope",
			scopedID:   "fca2b581-02fc-40e1-b2df-711cd11a3044:schedule:populate-node-registry",
			tenantUUID: tenantUUID,
			want:       "schedule:populate-node-registry",
			wantOK:     true,
		},
		{
			name:       "accepts renamed human tenant ID",
			scopedID:   "old-oci-hsg:fca2b581-02fc-40e1-b2df-711cd11a3044:schedule_populate_node_registry",
			tenantUUID: tenantUUID,
			want:       "schedule_populate_node_registry",
			wantOK:     true,
		},
		{
			name:       "rejects mismatched UUID",
			scopedID:   "oci-hsg:11111111-1111-1111-1111-111111111111:schedule_populate_node_registry",
			tenantUUID: tenantUUID,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, gotOK := OriginalIDFromScopedID(tc.scopedID, tc.tenantUUID)
			if got != tc.want || gotOK != tc.wantOK {
				t.Fatalf("OriginalIDFromScopedID(%q, %q) = (%q, %v), want (%q, %v)", tc.scopedID, tc.tenantUUID, got, gotOK, tc.want, tc.wantOK)
			}
		})
	}
}
