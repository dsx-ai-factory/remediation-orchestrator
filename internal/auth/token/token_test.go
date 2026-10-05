// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package token

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
)

type testOIDCServer struct {
	srv *httptest.Server
	key *rsa.PrivateKey
	kid string
}

func newTestOIDCServer(t *testing.T) *testOIDCServer {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating RSA key: %v", err)
	}

	s := &testOIDCServer{key: key, kid: "test-key-1"}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.handleDiscovery)
	mux.HandleFunc("GET /keys", s.handleJWKS)

	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)

	return s
}

func (s *testOIDCServer) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]string{
		"issuer":                 s.srv.URL,
		"jwks_uri":               s.srv.URL + "/keys",
		"authorization_endpoint": s.srv.URL + "/auth",
		"token_endpoint":         s.srv.URL + "/token",
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(doc)
}

func (s *testOIDCServer) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rsaPublicJWKS(&s.key.PublicKey, s.kid))
}

func rsaPublicJWKS(pub *rsa.PublicKey, kid string) map[string]any {
	return map[string]any{
		"keys": []map[string]string{
			{
				"kty": "RSA",
				"alg": "RS256",
				"use": "sig",
				"kid": kid,
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			},
		},
	}
}

type tokenClaims struct {
	jwt.RegisteredClaims
	Email           string   `json:"email,omitempty"`
	Name            string   `json:"name,omitempty"`
	Groups          []string `json:"groups,omitempty"`
	AuthorizedParty string   `json:"azp,omitempty"`
	ApplicationID   string   `json:"appid,omitempty"`
}

func (s *testOIDCServer) issueToken(t *testing.T, opts tokenClaims) string {
	t.Helper()

	if opts.Issuer == "" {
		opts.Issuer = s.srv.URL
	}
	if opts.IssuedAt == nil {
		opts.IssuedAt = jwt.NewNumericDate(time.Now())
	}
	if opts.ExpiresAt == nil {
		opts.ExpiresAt = jwt.NewNumericDate(time.Now().Add(time.Hour))
	}

	jwtToken := jwt.NewWithClaims(jwt.SigningMethodRS256, opts)
	jwtToken.Header["kid"] = s.kid

	raw, err := jwtToken.SignedString(s.key)
	if err != nil {
		t.Fatalf("signing token: %v", err)
	}
	return raw
}

func TestNewTokenValidator(t *testing.T) {
	oidcSrv := newTestOIDCServer(t)

	t.Run("successful discovery", func(t *testing.T) {
		v, err := NewTokenValidator(context.Background(), oidcSrv.srv.URL, "test-client")
		if err != nil {
			t.Fatalf("NewTokenValidator() error: %v", err)
		}
		if v.verifier == nil {
			t.Fatal("verifier is nil")
		}
	})

	t.Run("unreachable issuer", func(t *testing.T) {
		_, err := NewTokenValidator(context.Background(), "http://127.0.0.1:1", "test-client")
		if err == nil {
			t.Fatal("expected error for unreachable issuer")
		}
	})

	t.Run("bad discovery response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintln(w, "this is not json")
		}))
		t.Cleanup(srv.Close)

		_, err := NewTokenValidator(context.Background(), srv.URL, "client")
		if err == nil {
			t.Fatal("expected error for invalid discovery document")
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := NewTokenValidator(ctx, "http://localhost:5556/dex", "client")
		if err == nil {
			t.Fatal("expected error for canceled context")
		}
	})
}

func TestValidateToken(t *testing.T) {
	oidcSrv := newTestOIDCServer(t)
	clientID := "test-client"

	v, err := NewTokenValidator(context.Background(), oidcSrv.srv.URL, clientID)
	if err != nil {
		t.Fatalf("setup: NewTokenValidator: %v", err)
	}

	tests := []struct {
		name         string
		token        func(t *testing.T) string
		wantErr      bool
		wantEmail    string
		wantSub      string
		wantClientID string
	}{
		{
			name: "valid token with all claims",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:  "user-123",
						Audience: jwt.ClaimStrings{clientID},
					},
					Email:  "admin@example.com",
					Name:   "Admin User",
					Groups: []string{"maestro-admins", "engineering"},
				})
			},
			wantEmail: "admin@example.com",
			wantSub:   "user-123",
		},
		{
			name: "valid token with minimal claims",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:  "svc-456",
						Audience: jwt.ClaimStrings{clientID},
					},
				})
			},
			wantSub: "svc-456",
		},
		{
			name: "v2 application token uses azp as client ID",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:  "service-principal",
						Audience: jwt.ClaimStrings{clientID},
					},
					AuthorizedParty: "v2-client",
				})
			},
			wantSub:      "service-principal",
			wantClientID: "v2-client",
		},
		{
			name: "v1 application token uses appid as client ID",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:  "service-principal",
						Audience: jwt.ClaimStrings{clientID},
					},
					ApplicationID: "v1-client",
				})
			},
			wantSub:      "service-principal",
			wantClientID: "v1-client",
		},
		{
			name: "wrong audience",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:  "user-1",
						Audience: jwt.ClaimStrings{"wrong-client"},
					},
				})
			},
			wantErr: true,
		},
		{
			name: "expired token",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Subject:   "user-1",
						Audience:  jwt.ClaimStrings{clientID},
						IssuedAt:  jwt.NewNumericDate(time.Now().Add(-2 * time.Hour)),
						ExpiresAt: jwt.NewNumericDate(time.Now().Add(-1 * time.Hour)),
					},
				})
			},
			wantErr: true,
		},
		{
			name: "wrong issuer",
			token: func(t *testing.T) string {
				return oidcSrv.issueToken(t, tokenClaims{
					RegisteredClaims: jwt.RegisteredClaims{
						Issuer:   "https://evil.example.com",
						Subject:  "user-1",
						Audience: jwt.ClaimStrings{clientID},
					},
				})
			},
			wantErr: true,
		},
		{
			name:    "garbage token",
			token:   func(t *testing.T) string { return "not.a.jwt" },
			wantErr: true,
		},
		{
			name:    "empty token",
			token:   func(t *testing.T) string { return "" },
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims, err := v.ValidateToken(context.Background(), tt.token(t))
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if claims.Email != tt.wantEmail {
				t.Errorf("Email = %q, want %q", claims.Email, tt.wantEmail)
			}
			if claims.Subject != tt.wantSub {
				t.Errorf("Subject = %q, want %q", claims.Subject, tt.wantSub)
			}
			if claims.ClientID() != tt.wantClientID {
				t.Errorf("ClientID() = %q, want %q", claims.ClientID(), tt.wantClientID)
			}
		})
	}
}

func TestClaimsClientIDPrefersAZP(t *testing.T) {
	claims := &Claims{AuthorizedParty: "v2-client", ApplicationID: "v1-client"}
	if got := claims.ClientID(); got != "v2-client" {
		t.Fatalf("ClientID() = %q, want v2-client", got)
	}
}

func TestValidateTokenPreservesGroups(t *testing.T) {
	oidcSrv := newTestOIDCServer(t)
	clientID := "test-client"

	v, err := NewTokenValidator(context.Background(), oidcSrv.srv.URL, clientID)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	groups := []string{"maestro-admins", "infra-team", "oncall"}
	rawToken := oidcSrv.issueToken(t, tokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:  "user-1",
			Audience: jwt.ClaimStrings{clientID},
		},
		Email:  "test@example.com",
		Groups: groups,
	})

	claims, err := v.ValidateToken(context.Background(), rawToken)
	if err != nil {
		t.Fatalf("ValidateToken() error: %v", err)
	}

	if len(claims.Groups) != len(groups) {
		t.Fatalf("Groups length = %d, want %d", len(claims.Groups), len(groups))
	}
	for i, g := range claims.Groups {
		if g != groups[i] {
			t.Errorf("Groups[%d] = %q, want %q", i, g, groups[i])
		}
	}
}

func TestValidateTokenSignedWithWrongKey(t *testing.T) {
	oidcSrv := newTestOIDCServer(t)
	clientID := "test-client"

	v, err := NewTokenValidator(context.Background(), oidcSrv.srv.URL, clientID)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating wrong key: %v", err)
	}

	claims := tokenClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    oidcSrv.srv.URL,
			Subject:   "attacker",
			Audience:  jwt.ClaimStrings{clientID},
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}

	jwtToken := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	jwtToken.Header["kid"] = "wrong-kid"

	raw, err := jwtToken.SignedString(wrongKey)
	if err != nil {
		t.Fatalf("signing: %v", err)
	}

	_, err = v.ValidateToken(context.Background(), raw)
	if err == nil {
		t.Fatal("expected error for token signed with wrong key")
	}
}
