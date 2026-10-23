// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package rbac

import "context"

// ScopeChecker reports whether the caller identified by ctx is granted the
// given scope. Injected once per request by authz.WithAuthorizer.
type ScopeChecker func(ctx context.Context, scope string) bool

type scopeCheckerKey struct{}

// ContextWithScopeChecker stores fn in ctx for UI gating.
func ContextWithScopeChecker(ctx context.Context, fn ScopeChecker) context.Context {
	return context.WithValue(ctx, scopeCheckerKey{}, fn)
}

// ScopeCheckerFromContext returns the ScopeChecker stored by ContextWithScopeChecker.
func ScopeCheckerFromContext(ctx context.Context) (ScopeChecker, bool) {
	fn, ok := ctx.Value(scopeCheckerKey{}).(ScopeChecker)
	return fn, ok
}

// Allowed reports whether the request context holds the given scope. No checker
// present means fail closed.
func Allowed(ctx context.Context, scope string) bool {
	check, ok := ScopeCheckerFromContext(ctx)
	return ok && check(ctx, scope)
}
