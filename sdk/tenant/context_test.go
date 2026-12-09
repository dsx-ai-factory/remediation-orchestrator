// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
)

func TestConfigRefChanged(t *testing.T) {
	if changed, err := ConfigRefChanged(t.Context()); changed || err != nil {
		t.Fatalf("static module: changed=%t error=%v", changed, err)
	}
	wantErr := errors.New("config read failed")
	var ctx context.Context
	ctx = WithConfigRefChangeProbe(t.Context(), func(readCtx context.Context) (bool, error) {
		if readCtx != ctx {
			t.Fatal("config probe did not receive the current activity context")
		}
		return true, wantErr
	})
	if changed, err := ConfigRefChanged(ctx); !changed || !errors.Is(err, wantErr) {
		t.Fatalf("dynamic module: changed=%t error=%v", changed, err)
	}
}

func TestRoleMappingFromParsedConfig(t *testing.T) {
	// A tenant with no [rbac] block, or one that names no default, has granted
	// nobody anything, so nobody gets in.
	t.Run("grants nothing without configuration", func(t *testing.T) {
		for _, config := range []*ParsedConfig{nil, {}, {RBAC: &RBACConfig{}}} {
			if got := RoleMappingFromParsedConfig(config).ResolveRole(&token.Claims{}).Name; got != "no-access" {
				t.Errorf("resolved role = %q, want no-access", got)
			}
		}
	})

	// A default_role that was written and does not resolve is a different
	// case from not configuring one. We cannot tell which role it meant, and
	// viewer is the guess that would serve reads a lockdown meant to stop.
	t.Run("unknown default role falls closed and is reported", func(t *testing.T) {
		config := &ParsedConfig{RBAC: &RBACConfig{DefaultRole: "unknown"}}

		if got := RoleMappingFromParsedConfig(config).ResolveRole(&token.Claims{}).Name; got != "no-access" {
			t.Errorf("resolved role = %q, want no-access", got)
		}
		problems := RoleNameProblemsFromParsedConfig(config)
		if len(problems) != 1 || problems[0].Field != "default_role" || problems[0].Value != "unknown" {
			t.Errorf("problems = %+v, want one default_role problem naming %q", problems, "unknown")
		}
	})

	t.Run("supports deny-by-default with an allowed group", func(t *testing.T) {
		mapping := RoleMappingFromParsedConfig(&ParsedConfig{RBAC: &RBACConfig{
			DefaultRole: "no-access",
			GroupMappings: []GroupMapping{
				{Group: "tenant-operators", Role: "operator"},
			},
		}})
		if got := mapping.ResolveRole(&token.Claims{Groups: []string{"unmatched"}}).Name; got != "no-access" {
			t.Errorf("unmatched role = %q, want no-access", got)
		}
		if got := mapping.ResolveRole(&token.Claims{Groups: []string{"tenant-operators"}}).Name; got != "operator" {
			t.Errorf("matched role = %q, want operator", got)
		}
	})

	t.Run("prioritizes group mappings over client mappings", func(t *testing.T) {
		mapping := RoleMappingFromParsedConfig(&ParsedConfig{RBAC: &RBACConfig{
			DefaultRole: "no-access",
			ClientMappings: []ClientMapping{
				{ClientID: "script-manager", Role: "script-uploader"},
			},
			GroupMappings: []GroupMapping{
				{Group: "tenant-admins", Role: "admin"},
			},
		}})
		claims := &token.Claims{
			AuthorizedParty: "script-manager",
			Groups:          []string{"tenant-admins"},
		}
		if got := mapping.ResolveRole(claims).Name; got != "admin" {
			t.Errorf("resolved group role = %q, want admin", got)
		}

		claims.Groups = []string{"unmatched"}
		if got := mapping.ResolveRole(claims).Name; got != "script-uploader" {
			t.Errorf("resolved client role = %q, want script-uploader", got)
		}
	})
}

func TestParsedConfigHasSlurmRackNamingPattern(t *testing.T) {
	tests := []struct {
		name   string
		config *ParsedConfig
		want   bool
	}{
		{name: "nil config", config: nil},
		{name: "missing rack configuration", config: &ParsedConfig{Modules: map[string]any{"slurm": map[string]any{}}}},
		{name: "empty node ID pattern", config: &ParsedConfig{Modules: map[string]any{"slurm": map[string]any{"rack_naming_pattern": map[string]any{}}}}},
		{name: "blank node ID pattern", config: &ParsedConfig{Modules: map[string]any{"slurm": map[string]any{"rack_naming_pattern": map[string]any{"node_id_pattern": "  "}}}}},
		{name: "configured node ID pattern", config: &ParsedConfig{Modules: map[string]any{"slurm": map[string]any{"rack_naming_pattern": map[string]any{"node_id_pattern": "(rack-[0-9]+)-node"}}}}, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.config.HasSlurmRackNamingPattern(); got != tt.want {
				t.Errorf("HasSlurmRackNamingPattern() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestNewContextAndFromContext(t *testing.T) {
	t.Run("injects and retrieves tenant context", func(t *testing.T) {
		tenantUUID := uuid.New()
		tc := &TenantContext{
			SelectedTenants: []uuid.UUID{tenantUUID},
		}

		ctx := NewContext(context.Background(), tc)
		got := FromContext(ctx)

		if got == nil {
			t.Fatal("expected TenantContext, got nil")
		}
		if len(got.SelectedTenants) != 1 {
			t.Errorf("got %d selected tenants, want 1", len(got.SelectedTenants))
		}
		if got.SelectedTenants[0] != tenantUUID {
			t.Errorf("got UUID %v, want %v", got.SelectedTenants[0], tenantUUID)
		}
	})

	t.Run("returns nil for context without tenant", func(t *testing.T) {
		got := FromContext(context.Background())
		if got != nil {
			t.Errorf("expected nil, got %v", got)
		}
	})
}

func TestIdentifierFromContext(t *testing.T) {
	if got := IdentifierFromContext(t.Context()); got != "" {
		t.Errorf("IdentifierFromContext() = %q without tenant context, want empty", got)
	}

	tenantUUID := uuid.New()
	tenantContext := &TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}}
	ctx := NewContext(t.Context(), tenantContext)
	if got := IdentifierFromContext(ctx); got != tenantUUID.String() {
		t.Errorf("IdentifierFromContext() = %q, want UUID %q", got, tenantUUID)
	}

	tenantContext.TenantID = "default&ops"
	if got := IdentifierFromContext(ctx); got != tenantContext.TenantID {
		t.Errorf("IdentifierFromContext() = %q, want ID %q", got, tenantContext.TenantID)
	}
}

func TestTenantContextPrimaryTenant(t *testing.T) {
	t.Run("returns nil for nil context", func(t *testing.T) {
		var tc *TenantContext
		if tc.PrimaryTenant() != nil {
			t.Error("expected nil for nil context")
		}
	})

	t.Run("returns nil when no tenants selected", func(t *testing.T) {
		tc := &TenantContext{}
		if tc.PrimaryTenant() != nil {
			t.Error("expected nil when no tenants selected")
		}
	})

	t.Run("returns nil when tenant infos not loaded", func(t *testing.T) {
		tc := &TenantContext{
			SelectedTenants: []uuid.UUID{uuid.New()},
			TenantInfos:     nil,
		}
		if tc.PrimaryTenant() != nil {
			t.Error("expected nil when tenant infos not loaded")
		}
	})

	t.Run("returns primary tenant info", func(t *testing.T) {
		tenantUUID1 := uuid.New()
		tenantUUID2 := uuid.New()
		info1 := &TenantInfo{Tenant: &tenantstore.Tenant{UUID: tenantUUID1}}
		info2 := &TenantInfo{Tenant: &tenantstore.Tenant{UUID: tenantUUID2}}

		tc := &TenantContext{
			SelectedTenants: []uuid.UUID{tenantUUID1, tenantUUID2},
			TenantInfos: map[uuid.UUID]*TenantInfo{
				tenantUUID1: info1,
				tenantUUID2: info2,
			},
		}

		got := tc.PrimaryTenant()
		if got != info1 {
			t.Errorf("got %v, want %v", got, info1)
		}
	})
}

func TestTenantContextPrimaryTenantUUID(t *testing.T) {
	t.Run("returns nil for nil context", func(t *testing.T) {
		var tc *TenantContext
		if tc.PrimaryTenantUUID() != nil {
			t.Error("expected nil for nil context")
		}
	})

	t.Run("returns nil when no tenants selected", func(t *testing.T) {
		tc := &TenantContext{}
		if tc.PrimaryTenantUUID() != nil {
			t.Error("expected nil when no tenants selected")
		}
	})

	t.Run("returns primary tenant UUID", func(t *testing.T) {
		tenantUUID := uuid.New()
		tc := &TenantContext{
			SelectedTenants: []uuid.UUID{tenantUUID},
		}

		got := tc.PrimaryTenantUUID()
		if got == nil {
			t.Fatal("expected non-nil UUID")
		}
		if *got != tenantUUID {
			t.Errorf("got %v, want %v", *got, tenantUUID)
		}
	})
}

func TestTenantDisplayLabel(t *testing.T) {
	tests := []struct {
		name        string
		id          string
		displayName string
		want        string
	}{
		{
			name:        "combines ID and display name",
			id:          "pdx-prod",
			displayName: "NVIDIA DGX Cloud",
			want:        "pdx-prod - NVIDIA DGX Cloud",
		},
		{
			name: "falls back to ID",
			id:   "pdx-prod",
			want: "pdx-prod",
		},
		{
			name:        "falls back to display name",
			displayName: "NVIDIA DGX Cloud",
			want:        "NVIDIA DGX Cloud",
		},
		{
			name:        "trims values",
			id:          " pdx-prod ",
			displayName: " NVIDIA DGX Cloud ",
			want:        "pdx-prod - NVIDIA DGX Cloud",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TenantDisplayLabel(tt.id, tt.displayName); got != tt.want {
				t.Errorf("TenantDisplayLabel() = %q, want %q", got, tt.want)
			}
		})
	}
}
