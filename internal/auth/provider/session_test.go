// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/session"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/neilotoole/slogt"
)

type mockSessionStore struct {
	tokens map[string]string
}

func (m *mockSessionStore) Lookup(_ context.Context, sessionID string) (string, error) {
	tok, ok := m.tokens[sessionID]
	if !ok {
		return "", errors.New("not found")
	}
	return tok, nil
}

type mockTokenValidator struct {
	claims map[string]*token.Claims
}

func (m *mockTokenValidator) ValidateToken(_ context.Context, rawToken string) (*token.Claims, error) {
	c, ok := m.claims[rawToken]
	if !ok {
		return nil, errors.New("invalid token")
	}
	return c, nil
}

func TestSession_NoCookie(t *testing.T) {
	s := NewSession(&mockSessionStore{}, &mockTokenValidator{}, slogt.New(t))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got, _ := s.Authenticate(r); got != nil {
		t.Errorf("expected nil claims, got %+v", got)
	}
}

func TestSession_StoreError(t *testing.T) {
	s := NewSession(&mockSessionStore{tokens: map[string]string{}}, &mockTokenValidator{}, slogt.New(t))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: session.CookieName, Value: "unknown"})
	if got, _ := s.Authenticate(r); got != nil {
		t.Errorf("expected nil claims, got %+v", got)
	}
}

func TestSession_InvalidToken(t *testing.T) {
	store := &mockSessionStore{tokens: map[string]string{"sess-1": "bad-token"}}
	validator := &mockTokenValidator{claims: map[string]*token.Claims{}}
	s := NewSession(store, validator, slogt.New(t))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: session.CookieName, Value: "sess-1"})
	if got, _ := s.Authenticate(r); got != nil {
		t.Errorf("expected nil claims, got %+v", got)
	}
}

func TestSession_ValidToken(t *testing.T) {
	want := &token.Claims{Email: "user@example.com", Subject: "user-1"}
	store := &mockSessionStore{tokens: map[string]string{"sess-1": "good-token"}}
	validator := &mockTokenValidator{claims: map[string]*token.Claims{"good-token": want}}
	s := NewSession(store, validator, slogt.New(t))

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: session.CookieName, Value: "sess-1"})
	got, recognized := s.Authenticate(r)
	if !recognized || got == nil {
		t.Fatal("expected authentication, got nil")
	}
	if got.Claims.Email != want.Email {
		t.Errorf("Email = %q, want %q", got.Claims.Email, want.Email)
	}
	if got.Mechanism != "OIDC" {
		t.Errorf("Mechanism = %q, want OIDC", got.Mechanism)
	}
	if got.RawToken != "good-token" {
		t.Errorf("RawToken = %q, want the stored token", got.RawToken)
	}
	if got.AuthHeader != "Authorization: Bearer good-token" {
		t.Errorf("AuthHeader = %q, want bearer header", got.AuthHeader)
	}
}
