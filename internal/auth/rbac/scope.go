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
