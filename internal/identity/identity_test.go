// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package identity

import (
	"encoding/json"
	"testing"
)

func TestIdentityValid(t *testing.T) {
	cases := []struct {
		name string
		id   Identity
		want bool
	}{
		{name: "zero value invalid", id: Identity{}, want: false},
		{name: "user with actor valid", id: Identity{Type: TypeUser, ActorID: "a@nvidia.com"}, want: true},
		{name: "user without actor invalid", id: Identity{Type: TypeUser}, want: false},
		{name: "workflow with actor valid", id: Identity{Type: TypeWorkflow, ActorID: "scheduled-repair"}, want: true},
		{name: "workflow without actor invalid", id: Identity{Type: TypeWorkflow}, want: false},
		{name: "tenant without actor invalid", id: Identity{TenantIdentity: TenantIdentity{TenantUUID: "tenant-uuid", TenantID: "tenant-id"}}, want: false},
		{name: "unknown type invalid", id: Identity{Type: Type("service"), ActorID: "svc"}, want: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.id.Valid(); got != c.want {
				t.Errorf("Valid() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestIdentityIsZero(t *testing.T) {
	cases := []struct {
		name string
		id   Identity
		want bool
	}{
		{name: "zero value", id: Identity{}, want: true},
		{name: "invalid but set", id: Identity{Type: TypeUser}, want: false},
		{name: "tenant only", id: Identity{TenantIdentity: TenantIdentity{TenantUUID: "tenant-uuid"}}, want: false},
		{name: "valid user", id: ForUser("a@nvidia.com", ""), want: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.id.IsZero(); got != c.want {
				t.Errorf("IsZero() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestForUser(t *testing.T) {
	cases := []struct {
		name string
		got  Identity
		want Identity
	}{
		{
			name: "with session",
			got:  ForUser("a@nvidia.com", "req-1"),
			want: Identity{
				Type:      TypeUser,
				ActorID:   "a@nvidia.com",
				SessionID: "req-1",
			},
		},
		{
			name: "without session",
			got:  ForUser("a@nvidia.com", ""),
			want: Identity{
				Type:    TypeUser,
				ActorID: "a@nvidia.com",
			},
		},
		{
			name: "without actor",
			got:  ForUser("", "req-1"),
			want: Identity{
				Type:      TypeUser,
				SessionID: "req-1",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Errorf("got %+v, want %+v", c.got, c.want)
			}
		})
	}
}

func TestForWorkflow(t *testing.T) {
	cases := []struct {
		name string
		got  Identity
		want Identity
	}{
		{
			name: "with actor",
			got:  ForWorkflow("scheduled-repair"),
			want: Identity{Type: TypeWorkflow, ActorID: "scheduled-repair"},
		},
		{
			name: "without actor",
			got:  ForWorkflow(""),
			want: Identity{Type: TypeWorkflow},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.got != c.want {
				t.Errorf("got %+v, want %+v", c.got, c.want)
			}
		})
	}
}

func TestWithTenant(t *testing.T) {
	got := ForUser("user@nvidia.com", "req-1").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})
	want := Identity{
		Type:      TypeUser,
		ActorID:   "user@nvidia.com",
		SessionID: "req-1",
		TenantIdentity: TenantIdentity{
			TenantUUID: "00000000-0000-0000-0000-000000000001",
			TenantID:   "default",
		},
	}
	if got != want {
		t.Errorf("WithTenant() = %+v, want %+v", got, want)
	}
	if !got.Valid() {
		t.Errorf("WithTenant() made user identity invalid: %+v", got)
	}
}

func TestWithMissingTenantFields(t *testing.T) {
	tenant := TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	}

	t.Run("fills missing tenant fields", func(t *testing.T) {
		got := ForUser("user@nvidia.com", "req-1").WithMissingTenantFields(tenant)
		want := ForUser("user@nvidia.com", "req-1").WithTenant(tenant)
		if got != want {
			t.Errorf("WithMissingTenantFields() = %+v, want %+v", got, want)
		}
	})

	t.Run("preserves existing tenant fields", func(t *testing.T) {
		got := ForUser("user@nvidia.com", "req-1").
			WithTenant(TenantIdentity{TenantUUID: "existing-uuid", TenantID: "existing-id"}).
			WithMissingTenantFields(tenant)
		want := ForUser("user@nvidia.com", "req-1").
			WithTenant(TenantIdentity{TenantUUID: "existing-uuid", TenantID: "existing-id"})
		if got != want {
			t.Errorf("WithMissingTenantFields() = %+v, want %+v", got, want)
		}
	})

	t.Run("fills only missing tenant fields", func(t *testing.T) {
		got := ForUser("user@nvidia.com", "req-1").
			WithTenant(TenantIdentity{TenantID: "existing-id"}).
			WithMissingTenantFields(tenant)
		want := ForUser("user@nvidia.com", "req-1").
			WithTenant(TenantIdentity{TenantUUID: tenant.TenantUUID, TenantID: "existing-id"})
		if got != want {
			t.Errorf("WithMissingTenantFields() = %+v, want %+v", got, want)
		}
	})
}

func TestIdentityJSONShape(t *testing.T) {
	id := ForUser("user@nvidia.com", "req-1").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})
	got, err := json.Marshal(id)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	want := `{"type":"user","tenant_uuid":"00000000-0000-0000-0000-000000000001","tenant_id":"default","actor_id":"user@nvidia.com","session_id":"req-1"}`
	if string(got) != want {
		t.Errorf("Marshal() = %s, want %s", got, want)
	}

	var roundTrip Identity
	if err := json.Unmarshal(got, &roundTrip); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if roundTrip != id {
		t.Errorf("roundTrip = %+v, want %+v", roundTrip, id)
	}
}

func TestWorkflowIdentityJSONShape(t *testing.T) {
	id := ForWorkflow("scheduled-repair")
	got, err := json.Marshal(id)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	want := `{"type":"workflow","actor_id":"scheduled-repair"}`
	if string(got) != want {
		t.Errorf("Marshal() = %s, want %s", got, want)
	}

	var roundTrip Identity
	if err := json.Unmarshal(got, &roundTrip); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if roundTrip != id {
		t.Errorf("roundTrip = %+v, want %+v", roundTrip, id)
	}
}
