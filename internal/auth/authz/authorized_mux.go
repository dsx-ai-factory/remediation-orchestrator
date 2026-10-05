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
