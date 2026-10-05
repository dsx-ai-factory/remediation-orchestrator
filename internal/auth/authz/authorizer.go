// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package authz

import (
	"context"
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// Authorizer decides whether the current request context can access a scope.
type Authorizer interface {
	Authorize(ctx context.Context, scope string) error
	IsEnforced() bool
}

// AllowAllAuthorizer permits every request. Used when no auth provider is configured or when running in dev mode.
type AllowAllAuthorizer struct{}

// NewAllowAllAuthorizer creates an authorizer that never denies access.
func NewAllowAllAuthorizer() *AllowAllAuthorizer {
	return &AllowAllAuthorizer{}
}

// Authorize always succeeds.
func (a *AllowAllAuthorizer) Authorize(_ context.Context, _ string) error {
	return nil
}

func (a *AllowAllAuthorizer) IsEnforced() bool {
	return false
}

// RBACAuthorizer authorizes tenant-scoped roles and deployment-wide Site Admin
// groups from OIDC claims.
type RBACAuthorizer struct {
	siteAdminGroups map[string]struct{}
}

// NewRBACAuthorizer creates a built-in RBAC authorizer. Each argument is one
// deployment-level Site Admin OIDC group; pass no arguments when none are
// configured.
func NewRBACAuthorizer(siteAdminGroups ...string) *RBACAuthorizer {
	groups := make(map[string]struct{})
	for _, group := range siteAdminGroups {
		if group = strings.TrimSpace(group); group != "" {
			groups[group] = struct{}{}
		}
	}
	return &RBACAuthorizer{siteAdminGroups: groups}
}

// Authorize resolves the caller's role from context claims and verifies it
// holds the requested scope. Returns UnauthorizedError when no claims are
// present and ForbiddenError when the role is not allowed or lacks the scope.
//
// Members of a site-admin OIDC group are granted every scope.
func (a *RBACAuthorizer) Authorize(ctx context.Context, scope string) error {
	claims := token.ClaimsFromContext(ctx)
	if claims == nil {
		return &UnauthorizedError{Reason: "missing claims"}
	}
	if a.hasSiteAdminGroup(claims) {
		return nil
	}
	if scope == rbac.ScopeSiteAdmin {
		return &ForbiddenError{Scope: scope}
	}

	if role, ok := rbac.RoleFromContext(ctx); ok {
		if role.Scopes[scope] {
			return nil
		}
		return &ForbiddenError{Scope: scope}
	}

	mapping := RoleMappingFromContext(ctx)
	if rbac.HasScope(claims, scope, mapping) {
		return nil
	}

	return &ForbiddenError{
		Scope: scope,
	}
}

func (a *RBACAuthorizer) hasSiteAdminGroup(claims *token.Claims) bool {
	for _, group := range claims.Groups {
		if _, ok := a.siteAdminGroups[group]; ok {
			return true
		}
	}
	return false
}

func (a *RBACAuthorizer) IsEnforced() bool {
	return true
}

// UnauthorizedError indicates no authenticated principal is available.
type UnauthorizedError struct {
	Reason string
}

func (e *UnauthorizedError) Error() string {
	if e == nil {
		return "unauthorized"
	}
	if e.Reason == "" {
		return "unauthorized"
	}
	return fmt.Sprintf("unauthorized: %s", e.Reason)
}

// ForbiddenError indicates the principal lacks the requested scope.
type ForbiddenError struct {
	Scope string
}

func (e *ForbiddenError) Error() string {
	if e == nil {
		return "forbidden"
	}
	if e.Scope == "" {
		return "forbidden"
	}
	return fmt.Sprintf("forbidden: %s", e.Scope)
}

// RoleMappingFromContext returns the role mapping for the primary tenant.
// It is derived from the request-scoped parsed tenant config instead of cached
// on TenantInfo, so config edits are reflected as soon as the request context
// is rebuilt.
func RoleMappingFromContext(ctx context.Context) *rbac.RoleMapping {
	tc := tenant.FromContext(ctx)
	if tc == nil {
		return rbac.NewRoleMapping()
	}

	primary := tc.PrimaryTenant()
	if primary == nil {
		return rbac.NewRoleMapping()
	}
	return tenant.RoleMappingFromParsedConfig(primary.ParsedConfig)
}

// Enforced reports whether the authorizer applies real scope checks. Allow-all
// and nil authorizers are not enforced; dangerous admin-only UI should stay
// hidden until RBAC is configured.
func Enforced(az Authorizer) bool {
	if az == nil {
		return false
	}
	return az.IsEnforced()
}
