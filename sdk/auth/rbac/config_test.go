// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rbac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

func TestConfigValidation(t *testing.T) {
	for _, test := range []struct {
		name      string
		config    RBACConfig
		wantError string
	}{
		{name: "empty config"},
		{
			name: "all mapping types",
			config: RBACConfig{
				GroupMappings:     []GroupToRoleMapping{{Group: "operators", Role: "operator"}},
				ClaimRoleMappings: []ClaimRoleToRoleMapping{{ClaimRole: "maintainers", Role: "maintainer"}},
				ClientMappings:    []ClientToRoleMapping{{ClientID: "reporter", Role: "viewer"}},
			},
		},
		{"empty group", RBACConfig{GroupMappings: []GroupToRoleMapping{{Group: " ", Role: "viewer"}}}, "group_mappings: mapping key must not be empty"},
		{"empty claim role", RBACConfig{ClaimRoleMappings: []ClaimRoleToRoleMapping{{Role: "viewer"}}}, "role_mappings: mapping key must not be empty"},
		{"empty client", RBACConfig{ClientMappings: []ClientToRoleMapping{{Role: "viewer"}}}, "client_mappings: mapping key must not be empty"},
		{"duplicate group", RBACConfig{GroupMappings: []GroupToRoleMapping{{Group: "ops", Role: "viewer"}, {Group: "ops", Role: "admin"}}}, "group_mappings: duplicate mapping key"},
		{"duplicate claim role", RBACConfig{ClaimRoleMappings: []ClaimRoleToRoleMapping{{ClaimRole: "ops", Role: "viewer"}, {ClaimRole: "ops", Role: "admin"}}}, "role_mappings: duplicate mapping key"},
		{"duplicate client", RBACConfig{ClientMappings: []ClientToRoleMapping{{ClientID: "client", Role: "viewer"}, {ClientID: "client", Role: "admin"}}}, "client_mappings: duplicate mapping key"},
		{"unknown group role", RBACConfig{GroupMappings: []GroupToRoleMapping{{Group: "ops", Role: "invalid"}}}, "unknown role"},
		{"site admin role", RBACConfig{ClaimRoleMappings: []ClaimRoleToRoleMapping{{ClaimRole: "ops", Role: "site-admin"}}}, "unknown role"},
		{"unknown client role", RBACConfig{ClientMappings: []ClientToRoleMapping{{ClientID: "client", Role: "invalid"}}}, "unknown role"},
	} {
		t.Run(test.name, func(t *testing.T) {
			for name, validate := range map[string]func() error{
				"RBACConfig": test.config.Validate,
				"SiteConfig": (SiteConfig{RBAC: test.config}).Validate,
			} {
				t.Run(name, func(t *testing.T) {
					err := validate()
					if test.wantError == "" {
						if err != nil {
							t.Fatal(err)
						}
					} else if err == nil || !strings.Contains(err.Error(), test.wantError) {
						t.Fatalf("error = %v, want %q", err, test.wantError)
					}
				})
			}
		})
	}
}

func TestLoadSiteRoleMappingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.toml")
	content := `
[[rbac.group_mappings]]
group = "operators"
role = "operator"
[[rbac.role_mappings]]
claim_role = "maintainers"
role = "maintainer"
[[rbac.client_mappings]]
client_id = "reporter"
role = "viewer"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	mapping, err := LoadSiteRoleMappingFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		claims *token.Claims
		want   string
	}{
		{"group", &token.Claims{Groups: []string{"operators"}}, "operator"},
		{"token role", &token.Claims{Roles: []string{"maintainers"}}, "maintainer"},
		{"client", &token.Claims{AuthorizedParty: "reporter"}, "viewer"},
		{"no match", &token.Claims{}, "no-access"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := mapping.ResolveRole(test.claims).Name; got != test.want {
				t.Fatalf("role = %q, want %q", got, test.want)
			}
		})
	}
}

func TestLoadSiteRoleMappingFileRejectsInvalidConfig(t *testing.T) {
	for _, test := range []struct {
		name, content, wantError string
	}{
		{"syntax", "[rbac", "read site config"},
		{"unknown field", "[rbac]\nunknown = true", "unknown field"},
		{"site admin membership", "[rbac]\nsite_admin_groups = ['admins']", "unknown field"},
		{"site default", "[rbac]\ndefault_role = 'admin'", "unknown field"},
		{"unknown role", "[[rbac.group_mappings]]\ngroup = 'ops'\nrole = 'invalid'", "unknown role"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "site.toml")
			if err := os.WriteFile(path, []byte(test.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadSiteRoleMappingFile(path); err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
		})
	}
	if _, err := LoadSiteRoleMappingFile(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Fatal("missing site config must fail")
	}
}

func TestLoadEmptySiteConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.toml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	mapping, err := LoadSiteRoleMappingFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, matched := mapping.MatchRole(&token.Claims{}); matched {
		t.Fatal("empty site policy must not supply a match")
	}
}
