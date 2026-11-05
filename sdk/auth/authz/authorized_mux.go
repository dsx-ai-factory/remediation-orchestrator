// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package authz

import (
	"net/http"
)

type serveMux interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handlerFunc func(http.ResponseWriter, *http.Request))
}

// AuthorizedMux registers HTTP handlers with mandatory scope authorization.
// Use HandleFunc for protected routes and HandlePublicFunc for routes that
// intentionally skip authorization.
type AuthorizedMux struct {
	inner serveMux
	az    Authorizer
}

// NewAuthorizedMux wraps inner with an Authorizer applied to every scoped registration.
// A nil authorizer falls back to AllowAll (tests/dev).
func NewAuthorizedMux(inner serveMux, az Authorizer) *AuthorizedMux {
	if az == nil {
		az = NewAllowAllAuthorizer()
	}
	return &AuthorizedMux{inner: inner, az: az}
}

// Authorizer returns the mux authorizer.
func (m *AuthorizedMux) Authorizer() Authorizer {
	return m.az
}

// IsEnforced allows routes to check enforcement without importing authz package.
func (m *AuthorizedMux) IsEnforced() bool {
	return m.az.IsEnforced()
}

// HandleFunc registers a handler that requires the given scope.
func (m *AuthorizedMux) HandleFunc(pattern, scope string, handler http.HandlerFunc) {
	m.inner.HandleFunc(pattern, RequireFunc(m.az, scope, handler))
}

// HandlePublicFunc registers a handler without scope authorization.
func (m *AuthorizedMux) HandlePublicFunc(pattern string, handler http.HandlerFunc) {
	m.inner.HandleFunc(pattern, handler)
}

// HandleScoped registers an http.Handler that requires the given scope.
func (m *AuthorizedMux) HandleScoped(pattern, scope string, handler http.Handler) {
	m.inner.Handle(pattern, Require(m.az, scope)(handler))
}

// HandlePublic registers an http.Handler without scope authorization.
func (m *AuthorizedMux) HandlePublic(pattern string, handler http.Handler) {
	m.inner.Handle(pattern, handler)
}
