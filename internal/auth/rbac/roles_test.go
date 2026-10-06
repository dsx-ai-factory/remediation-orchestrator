// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package rbac

import (
	"slices"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

func TestResolveRole(t *testing.T) {
	mapping := NewRoleMapping().
		Add("maestro-admins", RoleAdmin).
		Add("maestro-maintainers", RoleMaintainer).
		Add("maestro-operators", RoleOperator).
		Add("maestro-viewers", RoleViewer).
		AddClaimRole("maestro-script-uploader", RoleMaintainer).
		AddClaimRole("maestro-operator", RoleOperator).
		AddClient("script-manager", RoleScriptUploader)

	tests := []struct {
		name     string
		claims   *token.Claims
		wantRole string
	}{
		{
			name:     "nil claims returns the default",
			claims:   nil,
			wantRole: "no-access",
		},
		{
			name:     "no matching groups returns the default",
			claims:   &token.Claims{Groups: []string{"unrelated-group"}},
			wantRole: "no-access",
		},
		{
			name:     "application client",
			claims:   &token.Claims{AuthorizedParty: "script-manager"},
			wantRole: "script-uploader",
		},
		{
			name: "group mapping takes precedence over application client",
			claims: &token.Claims{
				AuthorizedParty: "script-manager",
				Groups:          []string{"maestro-admins"},
				Roles:           []string{"maestro-script-uploader"},
			},
			wantRole: "admin",
		},
		{
			name: "claim role mapping takes precedence over application client",
			claims: &token.Claims{
				AuthorizedParty: "script-manager",
				Roles:           []string{"maestro-script-uploader"},
			},
			wantRole: "maintainer",
		},
		{
			name: "application client follows unmatched group and role claims",
			claims: &token.Claims{
				AuthorizedParty: "script-manager",
				Groups:          []string{"unrelated-group"},
				Roles:           []string{"unrelated-role"},
			},
			wantRole: "script-uploader",
		},
		{
			name:     "display identity is not an authorization key",
			claims:   &token.Claims{Email: "script-manager"},
			wantRole: "no-access",
		},
		{
			name:     "admin group",
			claims:   &token.Claims{Groups: []string{"maestro-admins"}},
			wantRole: "admin",
		},
		{
			name:     "maintainer group",
			claims:   &token.Claims{Groups: []string{"maestro-maintainers"}},
			wantRole: "maintainer",
		},
		{
			name:     "operator group",
			claims:   &token.Claims{Groups: []string{"maestro-operators"}},
			wantRole: "operator",
		},
		{
			name:     "first match wins when multiple groups present",
			claims:   &token.Claims{Groups: []string{"maestro-viewers", "maestro-admins"}},
			wantRole: "admin",
		},
		{
			name:     "claim role",
			claims:   &token.Claims{Roles: []string{"maestro-script-uploader"}},
			wantRole: "maintainer",
		},
		{
			name:     "first configured claim role wins",
			claims:   &token.Claims{Roles: []string{"maestro-operator", "maestro-script-uploader"}},
			wantRole: "maintainer",
		},
		{
			name:     "group mapping takes precedence over claim role mapping",
			claims:   &token.Claims{Groups: []string{"maestro-viewers"}, Roles: []string{"maestro-script-uploader"}},
			wantRole: "viewer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mapping.ResolveRole(tt.claims)
			if got.Name != tt.wantRole {
				t.Errorf("ResolveRole() = %s, want %s", got.Name, tt.wantRole)
			}
		})
	}
}

func TestHasScope(t *testing.T) {
	mapping := NewRoleMapping().
		Add("admins", RoleAdmin).
		Add("maintainers", RoleMaintainer).
		Add("viewers", RoleViewer)

	tests := []struct {
		name   string
		claims *token.Claims
		scope  string
		want   bool
	}{
		{
			name:   "admin has script:admin",
			claims: &token.Claims{Groups: []string{"admins"}},
			scope:  ScopeScriptAdmin,
			want:   true,
		},
		{
			name:   "maintainer has script:write",
			claims: &token.Claims{Groups: []string{"maintainers"}},
			scope:  ScopeScriptWrite,
			want:   true,
		},
		{
			name:   "maintainer lacks workflow:terminate",
			claims: &token.Claims{Groups: []string{"maintainers"}},
			scope:  ScopeWorkflowTerminate,
			want:   false,
		},
		{
			name:   "viewer lacks script:write",
			claims: &token.Claims{Groups: []string{"viewers"}},
			scope:  ScopeScriptWrite,
			want:   false,
		},
		{
			name:   "viewer has script:read",
			claims: &token.Claims{Groups: []string{"viewers"}},
			scope:  ScopeScriptRead,
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HasScope(tt.claims, tt.scope, mapping)
			if got != tt.want {
				t.Errorf("HasScope(%s) = %v, want %v", tt.scope, got, tt.want)
			}
		})
	}
}

func TestRoleByName(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantName string
		wantOK   bool
	}{
		{name: "no-access", input: "no-access", wantName: "no-access", wantOK: true},
		{name: "none is not a role name", input: "none", wantName: "", wantOK: false},
		{name: "script uploader", input: "script-uploader", wantName: "script-uploader", wantOK: true},
		{name: "viewer", input: "viewer", wantName: "viewer", wantOK: true},
		{name: "operator", input: "operator", wantName: "operator", wantOK: true},
		{name: "maintainer", input: "maintainer", wantName: "maintainer", wantOK: true},
		{name: "admin", input: "admin", wantName: "admin", wantOK: true},
		{name: "unknown", input: "superadmin", wantName: "", wantOK: false},
		{name: "empty", input: "", wantName: "", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := RoleByName(tt.input)
			if ok != tt.wantOK {
				t.Fatalf("RoleByName(%q) ok = %v, want %v", tt.input, ok, tt.wantOK)
			}
			if got.Name != tt.wantName {
				t.Errorf("RoleByName(%q).Name = %q, want %q", tt.input, got.Name, tt.wantName)
			}
		})
	}
}

func TestNewRoleMappingFromConfig(t *testing.T) {
	mappings := []GroupToRoleMapping{
		{Group: "uuid-admins", Role: "admin"},
		{Group: "uuid-operators", Role: "operator"},
		{Group: "uuid-bogus", Role: "nonexistent"},
	}
	clientMappings := []ClientToRoleMapping{
		{ClientID: "script-manager", Role: "script-uploader"},
		{ClientID: "unknown-role-client", Role: "nonexistent"},
		{ClientID: "", Role: "admin"},
	}

	t.Run("resolves exact client IDs after group and role mappings", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(mappings, []ClaimRoleToRoleMapping{
			{ClaimRole: "workflow-maintainer", Role: "maintainer"},
		}, clientMappings, "viewer")

		claims := &token.Claims{
			AuthorizedParty: "script-manager",
			Groups:          []string{"uuid-admins"},
			Roles:           []string{"workflow-maintainer"},
		}
		if got := rm.ResolveRole(claims).Name; got != "admin" {
			t.Errorf("group role = %q, want admin", got)
		}

		claims = &token.Claims{
			AuthorizedParty: "script-manager",
			Roles:           []string{"workflow-maintainer"},
		}
		if got := rm.ResolveRole(claims).Name; got != "maintainer" {
			t.Errorf("claim role = %q, want maintainer", got)
		}

		claims = &token.Claims{
			AuthorizedParty: "script-manager",
			Groups:          []string{"unmatched-group"},
			Roles:           []string{"unmatched-role"},
		}
		if got := rm.ResolveRole(claims).Name; got != "script-uploader" {
			t.Errorf("client role = %q, want script-uploader", got)
		}

		claims = &token.Claims{AuthorizedParty: "different-client", Groups: []string{"uuid-admins"}}
		if got := rm.ResolveRole(claims).Name; got != "admin" {
			t.Errorf("unmatched client role = %q, want admin group mapping", got)
		}

		claims = &token.Claims{ApplicationID: "script-manager"}
		if got := rm.ResolveRole(claims).Name; got != "script-uploader" {
			t.Errorf("v1 client role = %q, want script-uploader", got)
		}
	})

	t.Run("skips invalid client mappings", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(nil, nil, clientMappings, "no-access")

		for _, claims := range []*token.Claims{
			{AuthorizedParty: "unknown-role-client"},
			{},
		} {
			if got := rm.ResolveRole(claims).Name; got != "no-access" {
				t.Errorf("ResolveRole(%+v) = %q, want no-access", claims, got)
			}
		}
	})

	t.Run("resolves configured groups", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(mappings, nil, nil, "viewer")

		got := rm.ResolveRole(&token.Claims{Groups: []string{"uuid-admins"}})
		if got.Name != "admin" {
			t.Errorf("expected admin, got %s", got.Name)
		}

		got = rm.ResolveRole(&token.Claims{Groups: []string{"uuid-operators"}})
		if got.Name != "operator" {
			t.Errorf("expected operator, got %s", got.Name)
		}
	})

	t.Run("unknown role in config falls closed", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(mappings, nil, nil, "viewer")

		got := rm.ResolveRole(&token.Claims{Groups: []string{"uuid-bogus"}})
		if got.Name != "no-access" {
			t.Errorf("expected no-access, got %s", got.Name)
		}
	})

	t.Run("uses configured default role", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(nil, nil, nil, "operator")

		got := rm.ResolveRole(&token.Claims{Groups: []string{"no-match"}})
		if got.Name != "operator" {
			t.Errorf("expected operator default, got %s", got.Name)
		}
	})

	t.Run("supports an explicit no-access default", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(mappings, nil, nil, "no-access")

		if got := rm.ResolveRole(&token.Claims{Groups: []string{"no-match"}}).Name; got != "no-access" {
			t.Errorf("unmatched role = %q, want no-access", got)
		}
		if got := rm.ResolveRole(&token.Claims{Groups: []string{"uuid-admins"}}).Name; got != "admin" {
			t.Errorf("matched role = %q, want admin", got)
		}
	})

	// A default_role that was written and does not resolve falls closed. A
	// misspelling of "viewer" and a misspelling of "no-access" look the same,
	// and only one of those guesses is safe.
	t.Run("falls closed for unknown default role", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(nil, nil, nil, "nonexistent")

		got := rm.ResolveRole(&token.Claims{Groups: []string{"no-match"}})
		if got.Name != "no-access" {
			t.Errorf("unknown default role resolved to %s, want no-access; viewer would serve reads to a tenant that asked to be locked down", got.Name)
		}
	})

	// Access is granted only where a tenant says so, so a tenant that named no
	// default grants nothing rather than falling through to viewer.
	t.Run("absent default role grants nothing", func(t *testing.T) {
		for _, defaultRole := range []string{"", "   "} {
			rm, _ := NewRoleMappingFromConfig(nil, nil, nil, defaultRole)
			if got := rm.ResolveRole(&token.Claims{}).Name; got != "no-access" {
				t.Errorf("default_role %q resolved to %q, want no-access", defaultRole, got)
			}
		}
	})

	t.Run("nil claims returns default role", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(mappings, nil, nil, "operator")

		got := rm.ResolveRole(nil)
		if got.Name != "operator" {
			t.Errorf("expected operator default for nil claims, got %s", got.Name)
		}
	})

	t.Run("resolves claim roles and falls closed on unknown names", func(t *testing.T) {
		rm, _ := NewRoleMappingFromConfig(nil, []ClaimRoleToRoleMapping{
			{ClaimRole: "maestro-script-uploader", Role: "maintainer"},
			{ClaimRole: "unknown-claim", Role: "not-a-role"},
		}, nil, "viewer")

		got := rm.ResolveRole(&token.Claims{Roles: []string{"maestro-script-uploader"}})
		if got.Name != "maintainer" {
			t.Errorf("expected maintainer, got %s", got.Name)
		}

		got = rm.ResolveRole(&token.Claims{Roles: []string{"unknown-claim"}})
		if got.Name != "no-access" {
			t.Errorf("expected no-access, got %s", got.Name)
		}
	})
}

func TestRoleScopeCompleteness(t *testing.T) {
	t.Run("no-access has no scopes", func(t *testing.T) {
		if len(RoleNoAccess.Scopes) != 0 {
			t.Errorf("no-access role has scopes: %v", RoleNoAccess.Scopes)
		}
	})

	// "none" is not a role name. The authorization provider setting already
	// reads none as allow-all, so accepting it here would put one word on both
	// ends of the access spectrum. A config carrying it is unresolvable, which
	// falls closed rather than granting viewer.
	t.Run("none is not a role name", func(t *testing.T) {
		if role, ok := RoleByName("none"); ok {
			t.Errorf("RoleByName(\"none\") = %q, want no match", role.Name)
		}
		rm, _ := NewRoleMappingFromConfig(nil, nil, nil, "none")
		if got := rm.ResolveRole(&token.Claims{}).Name; got != RoleNoAccess.Name {
			t.Errorf("default_role \"none\" resolved to %q, want %s", got, RoleNoAccess.Name)
		}
	})

	t.Run("script uploader has only script read and write", func(t *testing.T) {
		for _, scope := range AllScopes {
			want := scope == ScopeScriptRead || scope == ScopeScriptWrite
			if RoleScriptUploader.Scopes[scope] != want {
				t.Errorf("script-uploader scope %s = %t, want %t", scope, RoleScriptUploader.Scopes[scope], want)
			}
		}
		if len(RoleScriptUploader.Scopes) != 2 {
			t.Errorf("script-uploader scopes = %v, want exactly script:read and script:write", RoleScriptUploader.Scopes)
		}
	})

	t.Run("admin has every role-granted scope", func(t *testing.T) {
		for _, scope := range AllScopes {
			if scope == ScopeSiteAdmin {
				// site:admin is OIDC-group membership, not a built-in role grant.
				continue
			}
			if !RoleAdmin.Scopes[scope] {
				t.Errorf("admin role missing scope %s", scope)
			}
		}
	})

	t.Run("maintainer has every scope except workflow:terminate, tenant:write, and site:admin", func(t *testing.T) {
		for _, scope := range AllScopes {
			if scope == ScopeWorkflowTerminate || scope == ScopeTenantWrite || scope == ScopeSiteAdmin {
				if RoleMaintainer.Scopes[scope] {
					t.Errorf("maintainer role should not have scope %s", scope)
				}
				continue
			}
			if !RoleMaintainer.Scopes[scope] {
				t.Errorf("maintainer role missing scope %s", scope)
			}
		}
	})

	t.Run("operator scopes", func(t *testing.T) {
		operatorExpected := map[string]bool{
			ScopeWorkflowList:      true,
			ScopeWorkflowView:      true,
			ScopeWorkflowOperate:   true,
			ScopeScriptRead:        true,
			ScopeIndexerRead:       true,
			ScopeREPLRead:          true,
			ScopeREPLWrite:         true,
			ScopeTenantList:        true,
			ScopeTenantRead:        true,
			ScopeFeatureFlagRead:   true,
			ScopeSignalsRead:       true,
			ScopeFeatureFlagUpdate: true,
			ScopeArtifactRead:      true,
			ScopeSlurmView:         true,
			ScopeMCPRead:           true,
			ScopeNodeView:          true,
		}
		for _, scope := range AllScopes {
			if operatorExpected[scope] && !RoleOperator.Scopes[scope] {
				t.Errorf("operator role missing scope %s", scope)
			}
			if !operatorExpected[scope] && RoleOperator.Scopes[scope] {
				t.Errorf("operator role should not have scope %s", scope)
			}
		}
	})

	t.Run("viewer scopes", func(t *testing.T) {
		viewerExpected := map[string]bool{
			ScopeWorkflowList:    true,
			ScopeWorkflowView:    true,
			ScopeScriptRead:      true,
			ScopeIndexerRead:     true,
			ScopeREPLRead:        true,
			ScopeFeatureFlagRead: true,
			ScopeSignalsRead:     true,
			ScopeArtifactRead:    true,
			ScopeSlurmView:       true,
			ScopeMCPRead:         true,
			ScopeNodeView:        true,
			ScopeTenantList:      true,
		}
		for _, scope := range AllScopes {
			if viewerExpected[scope] && !RoleViewer.Scopes[scope] {
				t.Errorf("viewer role missing scope %s", scope)
			}
			if !viewerExpected[scope] && RoleViewer.Scopes[scope] {
				t.Errorf("viewer role should not have scope %s", scope)
			}
		}
	})
}

// TestEveryScopeAssignedToARole guards against orphan scopes: every scope in
// AllScopes must be granted by at least one built-in role, except deployment-wide
// scopes that are granted only via OIDC group membership.
func TestEveryScopeAssignedToARole(t *testing.T) {
	for _, scope := range AllScopes {
		if scope == ScopeSiteAdmin {
			continue
		}
		assigned := false
		for _, role := range builtinRoles {
			if role.Scopes[scope] {
				assigned = true
				break
			}
		}
		if !assigned {
			t.Errorf("scope %q is not assigned to any built-in role", scope)
		}
	}
}

func TestTenantScopeAssignment(t *testing.T) {
	t.Run("site:admin is not a built-in role grant", func(t *testing.T) {
		for _, role := range []Role{RoleNoAccess, RoleScriptUploader, RoleViewer, RoleOperator, RoleMaintainer, RoleAdmin} {
			if role.Scopes[ScopeSiteAdmin] {
				t.Errorf("%s should not have site:admin; it is granted via OIDC groups", role.Name)
			}
		}
	})

	t.Run("viewer can list but not read tenants", func(t *testing.T) {
		if !RoleViewer.Scopes[ScopeTenantList] {
			t.Error("viewer should have tenant:list")
		}
		if RoleViewer.Scopes[ScopeTenantRead] {
			t.Error("viewer should not have tenant:read")
		}
	})

	t.Run("operator can list and read tenants", func(t *testing.T) {
		if !RoleOperator.Scopes[ScopeTenantList] {
			t.Error("operator should have tenant:list")
		}
		if !RoleOperator.Scopes[ScopeTenantRead] {
			t.Error("operator should have tenant:read")
		}
	})

	t.Run("tenant:write is admin-only among built-in roles", func(t *testing.T) {
		if RoleScriptUploader.Scopes[ScopeTenantWrite] || RoleViewer.Scopes[ScopeTenantWrite] || RoleOperator.Scopes[ScopeTenantWrite] || RoleMaintainer.Scopes[ScopeTenantWrite] {
			t.Error("script-uploader/viewer/operator/maintainer should not have tenant:write")
		}
		if !RoleAdmin.Scopes[ScopeTenantWrite] {
			t.Error("admin should have tenant:write")
		}
	})
}

func TestScriptScopeAssignment(t *testing.T) {
	t.Run("maintainer can write scripts via script:write and script:admin", func(t *testing.T) {
		if !RoleMaintainer.Scopes[ScopeScriptWrite] {
			t.Error("maintainer should have script:write")
		}
		if !RoleMaintainer.Scopes[ScopeScriptAdmin] {
			t.Error("maintainer should have script:admin")
		}
	})

	t.Run("operator is read-only for scripts", func(t *testing.T) {
		if !RoleOperator.Scopes[ScopeScriptRead] {
			t.Error("operator should have script:read")
		}
		if RoleOperator.Scopes[ScopeScriptWrite] {
			t.Error("operator should not have script:write")
		}
		if RoleOperator.Scopes[ScopeScriptAdmin] {
			t.Error("operator should not have script:admin")
		}
	})
}

func TestRegisterScope(t *testing.T) {
	const scope = "test:module-manage"

	originalScopes := append([]string(nil), AllScopes...)
	originalRegistered := registeredExtra
	registeredExtra = map[string]bool{}
	t.Cleanup(func() {
		AllScopes = originalScopes
		registeredExtra = originalRegistered
		for _, role := range roleHierarchy {
			delete(role.Scopes, scope)
		}
	})

	RegisterScope(scope, RoleOperator)
	RegisterScope(scope, RoleOperator)

	if RoleNoAccess.Scopes[scope] {
		t.Error("no-access should never receive module-defined scopes")
	}
	if RoleViewer.Scopes[scope] {
		t.Error("viewer should not receive an operator scope")
	}
	for _, role := range []Role{RoleOperator, RoleMaintainer, RoleAdmin} {
		if !role.Scopes[scope] {
			t.Errorf("%s should receive an operator scope", role.Name)
		}
	}
	if len(AllScopes) != len(originalScopes)+1 {
		t.Fatalf("AllScopes length = %d, want %d", len(AllScopes), len(originalScopes)+1)
	}
	if got := AllScopes[len(AllScopes)-1]; got != scope {
		t.Errorf("last scope = %q, want %q", got, scope)
	}
}

// Tenant config is hand-edited TOML, so a role name only counts as unknown
// once casing and padding are ruled out. Anything that still does not resolve
// is reported, because callers treat it as a reason to deny rather than guess.
// Lookup is exact. Folding case or trimming padding would hand out a role
// that the same config grants to nobody today, so a differently cased name
// stays unknown and the operator is pointed at the fix instead.
func TestRoleByNameMatchesExactly(t *testing.T) {
	t.Parallel()

	if role, ok := RoleByName("viewer"); !ok || role.Name != RoleViewer.Name {
		t.Errorf("RoleByName(\"viewer\") = (%q, %t), want viewer", role.Name, ok)
	}
	for _, name := range []string{"Viewer", "  viewer  ", "VIEWER", "none", " None ", "vewer"} {
		if role, ok := RoleByName(name); ok {
			t.Errorf("RoleByName(%q) = %q, want no match", name, role.Name)
		}
	}
}

// The rendered problem names the field, the position, and the offending value,
// which is what an operator needs to find the line and fix it.
func TestRoleNameProblemString(t *testing.T) {
	t.Parallel()

	got := RoleNameProblem{Field: "default_role", Value: "Admin"}.String()
	want := `rbac.default_role has unknown role "Admin", so it grants no access`
	if got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
	got = RoleNameProblem{Field: "group_mappings", KeyName: "group", Key: "ops", Value: "vewer"}.String()
	want = `rbac.group_mappings group="ops" has unknown role "vewer", so it grants no access`
	if got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

// Every unresolvable role name is reported with the field and position an
// operator needs to fix it, and the entry is dropped so nobody inherits a
// permission the config failed to name.
func TestNewRoleMappingFromConfigReportsUnknownRoles(t *testing.T) {
	t.Parallel()

	rm, problems := NewRoleMappingFromConfig(
		[]GroupToRoleMapping{
			{Group: "ops", Role: "operator"},
			{Group: "typo", Role: "maintaner"},
		},
		[]ClaimRoleToRoleMapping{{ClaimRole: "bot", Role: "vewer"}},
		[]ClientToRoleMapping{
			{ClientID: "ci", Role: "script-uploader"},
			{ClientID: "deploy", Role: "adm1n"},
		},
		// Viewer, not no-access, so a caller landing on the default is
		// distinguishable from one that fell closed on a broken entry.
		"viewer",
	)

	want := []RoleNameProblem{
		{Field: "group_mappings", KeyName: "group", Key: "typo", Value: "maintaner"},
		{Field: "role_mappings", KeyName: "claim_role", Key: "bot", Value: "vewer"},
		{Field: "client_mappings", KeyName: "client_id", Key: "deploy", Value: "adm1n"},
	}
	if !slices.Equal(problems, want) {
		t.Fatalf("problems = %+v, want %+v", problems, want)
	}

	// The good entries still resolve, so one bad line does not cost a tenant
	// the mappings it got right.
	if got := rm.ResolveRole(&token.Claims{Groups: []string{"ops"}}).Name; got != "operator" {
		t.Errorf("mapped group resolved to %q, want operator", got)
	}
	// The broken entry falls closed instead of sending its members to the
	// default, which is viewer here.
	if got := rm.ResolveRole(&token.Claims{Groups: []string{"typo"}}).Name; got != "no-access" {
		t.Errorf("group with an unknown role resolved to %q, want no-access", got)
	}
	if got := rm.ResolveRole(&token.Claims{AuthorizedParty: "ci"}).Name; got != "script-uploader" {
		t.Errorf("mapped client resolved to %q, want script-uploader", got)
	}
	if got := rm.ResolveRole(&token.Claims{AuthorizedParty: "deploy"}).Name; got != "no-access" {
		t.Errorf("client with an unknown role resolved to %q, want no-access", got)
	}
	// A caller no entry matches still gets the configured default.
	if got := rm.ResolveRole(&token.Claims{Groups: []string{"nobody"}}).Name; got != "viewer" {
		t.Errorf("unmapped caller resolved to %q, want the default viewer", got)
	}
}

// The case the loud-role-names work exists for: a mapping written to hold a
// group back, misspelled. Dropping the entry would hand those members the
// tenant default, which is the door being closed.
func TestNewRoleMappingFromConfigTypoedLockdownDeniesRatherThanDefaults(t *testing.T) {
	t.Parallel()

	rm, problems := NewRoleMappingFromConfig(
		[]GroupToRoleMapping{{Group: "contractors", Role: "No-Access"}},
		nil,
		nil,
		"viewer",
	)
	if len(problems) != 1 {
		t.Fatalf("problems = %+v, want the misspelled entry reported", problems)
	}
	if got := rm.ResolveRole(&token.Claims{Groups: []string{"contractors"}}).Name; got != "no-access" {
		t.Errorf("group mapped to a misspelled no-access resolved to %q, want no-access", got)
	}
}

// Entries are matched in config order, so a broken entry shadows a later one
// for the same caller. That is the conservative reading of a config Remediation Orchestrator
// cannot fully understand, and it is loud rather than silent.
func TestNewRoleMappingFromConfigBrokenEntryShadowsLaterMatch(t *testing.T) {
	t.Parallel()

	rm, _ := NewRoleMappingFromConfig(
		[]GroupToRoleMapping{
			{Group: "typo", Role: "maintaner"},
			{Group: "ops", Role: "operator"},
		},
		nil,
		nil,
		"viewer",
	)
	claims := &token.Claims{Groups: []string{"typo", "ops"}}
	if got := rm.ResolveRole(claims).Name; got != "no-access" {
		t.Errorf("caller matching a broken entry first resolved to %q, want no-access", got)
	}
}

// An absent default_role is a tenant that configured no default, not a typo,
// and it has always meant viewer. Only a value that was written and does not
// resolve is reported.
func TestNewRoleMappingFromConfigDefaultRoleProblems(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		defaultRole string
		wantRole    string
		wantProblem bool
	}{
		{name: "empty is not a problem", defaultRole: "", wantRole: "no-access"},
		{name: "blank is not a problem", defaultRole: "   ", wantRole: "no-access"},
		{name: "known role", defaultRole: "operator", wantRole: "operator"},
		{name: "unknown falls closed and is reported", defaultRole: "vewer", wantRole: "no-access", wantProblem: true},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rm, problems := NewRoleMappingFromConfig(nil, nil, nil, tt.defaultRole)
			if got := rm.ResolveRole(&token.Claims{}).Name; got != tt.wantRole {
				t.Errorf("resolved %q, want %q", got, tt.wantRole)
			}
			if tt.wantProblem {
				want := []RoleNameProblem{{Field: "default_role", Value: tt.defaultRole}}
				if !slices.Equal(problems, want) {
					t.Errorf("problems = %+v, want %+v", problems, want)
				}
				return
			}
			if len(problems) != 0 {
				t.Errorf("problems = %+v, want none", problems)
			}
		})
	}
}
