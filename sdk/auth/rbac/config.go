// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rbac

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// SiteConfig contains deployment-owned settings shared across tenants.
type SiteConfig struct {
	RBAC RBACConfig `toml:"rbac"`
}

// RBACConfig supplies explicit matches only; defaults remain tenant-owned.
type RBACConfig struct {
	GroupMappings     []GroupToRoleMapping     `toml:"group_mappings"`
	ClaimRoleMappings []ClaimRoleToRoleMapping `toml:"role_mappings"`
	ClientMappings    []ClientToRoleMapping    `toml:"client_mappings"`
}

// Validate rejects invalid policy before it can change access decisions.
func (c SiteConfig) Validate() error {
	return c.RBAC.Validate()
}

// Validate rejects ambiguous keys and invalid roles rather than permitting
// callers to fall through to a tenant default unintentionally.
func (c RBACConfig) Validate() error {
	if err := validateKeys(c.GroupMappings, func(m GroupToRoleMapping) string { return m.Group }, "group_mappings"); err != nil {
		return err
	}
	if err := validateKeys(c.ClaimRoleMappings, func(m ClaimRoleToRoleMapping) string { return m.ClaimRole }, "role_mappings"); err != nil {
		return err
	}
	if err := validateKeys(c.ClientMappings, func(m ClientToRoleMapping) string { return m.ClientID }, "client_mappings"); err != nil {
		return err
	}
	_, problems := NewRoleMappingFromConfig(c.GroupMappings, c.ClaimRoleMappings, c.ClientMappings, "")
	if len(problems) > 0 {
		return fmt.Errorf("invalid RBAC roles: %s", strings.Join(ProblemStrings(problems), "; "))
	}
	return nil
}

// LoadSiteRoleMappingFile rejects invalid policy at startup rather than silently
// falling through to tenant defaults when a deployment intended to deny access.
func LoadSiteRoleMappingFile(path string) (*RoleMapping, error) {
	var config SiteConfig
	metadata, err := toml.DecodeFile(path, &config)
	if err != nil {
		return nil, fmt.Errorf("read site config %q: %w", path, err)
	}
	if unknown := metadata.Undecoded(); len(unknown) > 0 {
		return nil, fmt.Errorf("site config %q: unknown field %s", path, unknown[0])
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("site config %q: %w", path, err)
	}
	mapping, _ := NewRoleMappingFromConfig(config.RBAC.GroupMappings, config.RBAC.ClaimRoleMappings, config.RBAC.ClientMappings, "")
	return mapping, nil
}

func validateKeys[T any](entries []T, key func(T) string, field string) error {
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		value := key(entry)
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("rbac.%s: mapping key must not be empty", field)
		}
		if seen[value] {
			return fmt.Errorf("rbac.%s: duplicate mapping key %q", field, value)
		}
		seen[value] = true
	}
	return nil
}
