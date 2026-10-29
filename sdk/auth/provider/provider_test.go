// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/mockoidc"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

type stubProvider struct {
	auth       *token.Authentication
	recognized bool
}

func (s stubProvider) Authenticate(_ *http.Request) (*token.Authentication, bool) {
	return s.auth, s.recognized
}

func authWithEmail(email string) *token.Authentication {
	return &token.Authentication{Claims: &token.Claims{Email: email}}
}

func TestChainFirstMatchWins(t *testing.T) {
	first := stubProvider{auth: authWithEmail("first@example.com"), recognized: true}
	second := stubProvider{auth: authWithEmail("second@example.com"), recognized: true}
	chain := Chain{first, second}

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	got := chain.Authenticate(r)
	if got == nil || got.Claims.Email != "first@example.com" {
		t.Errorf("expected first@example.com, got %+v", got)
	}
}

func TestChainFallsThrough(t *testing.T) {
	first := stubProvider{}
	second := stubProvider{auth: authWithEmail("second@example.com"), recognized: true}
	chain := Chain{first, second}

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	got := chain.Authenticate(r)
	if got == nil || got.Claims.Email != "second@example.com" {
		t.Errorf("expected second@example.com, got %+v", got)
	}
}

func TestChainEmptyReturnsNil(t *testing.T) {
	chain := Chain{}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := chain.Authenticate(r); got != nil {
		t.Errorf("expected nil, got %+v", got)
	}
}

func TestChainAllFailReturnsNil(t *testing.T) {
	chain := Chain{stubProvider{}, stubProvider{}}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := chain.Authenticate(r); got != nil {
		t.Errorf("expected nil, got %+v", got)
	}
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{
			name: "NVProxy without Kubernetes",
		},
		{
			name:   "OIDC bearer without Kubernetes",
			config: Config{EnableOIDC: true, DisableNVProxy: true},
		},
		{
			name:   "both proxy providers without Kubernetes",
			config: Config{EnableOIDC: true},
		},
		{
			name:    "Kubernetes with NVProxy",
			config:  Config{EnableKubernetes: true},
			wantErr: "kubernetes authentication requires NVProxy authentication to be disabled",
		},
		{
			name:    "Kubernetes with OIDC bearer",
			config:  Config{EnableKubernetes: true, DisableNVProxy: true, EnableOIDC: true},
			wantErr: "kubernetes authentication cannot be combined with OIDC bearer authentication",
		},
		{
			name:    "Kubernetes with both proxy providers",
			config:  Config{EnableKubernetes: true, EnableOIDC: true},
			wantErr: "kubernetes authentication requires NVProxy authentication to be disabled",
		},
		{
			name:   "Kubernetes without proxy providers",
			config: Config{EnableKubernetes: true, DisableNVProxy: true},
		},
		{
			name: "Kubernetes with verified Dex and Teleport",
			config: Config{
				EnableKubernetes: true,
				DisableNVProxy:   true,
				DexIssuerURL:     "https://dex.example.com",
				EnableTeleport:   true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() error = %v, want nil", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("Validate() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestNewChainRejectsUnsafeKubernetesProviderCombinations(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{
			name:    "NVProxy",
			config:  Config{EnableKubernetes: true},
			wantErr: "kubernetes authentication requires NVProxy authentication to be disabled",
		},
		{
			name:    "OIDC bearer",
			config:  Config{EnableKubernetes: true, DisableNVProxy: true, EnableOIDC: true},
			wantErr: "kubernetes authentication cannot be combined with OIDC bearer authentication",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewChain(t.Context(), tt.config, slogt.New(t))
			if err == nil || err.Error() != tt.wantErr {
				t.Fatalf("NewChain() error = %v, want %q before Kubernetes initialization", err, tt.wantErr)
			}
		})
	}
}

func TestNewChainRequiresTeleportVerificationConfiguration(t *testing.T) {
	_, err := NewChain(t.Context(), Config{EnableTeleport: true}, slogt.New(t))
	if err == nil {
		t.Fatal("NewChain() error = nil, want missing Teleport configuration error")
	}
}

func TestNewChainRequiresKubernetesVerificationConfiguration(t *testing.T) {
	_, err := NewChain(t.Context(), Config{EnableKubernetes: true, DisableNVProxy: true}, slogt.New(t))
	if err == nil || !strings.Contains(err.Error(), "kubernetes token issuer is required") {
		t.Fatalf("NewChain() error = %v, want missing Kubernetes token issuer error", err)
	}
}

func TestNewChainTrustedJWTIssuers(t *testing.T) {
	tests := []struct {
		name    string
		config  Config
		wantErr string
	}{
		{
			name:    "NVProxy without issuers",
			wantErr: "trusted JWT issuers are required",
		},
		{
			name:    "OIDC without issuers",
			config:  Config{DisableNVProxy: true, EnableOIDC: true},
			wantErr: "trusted JWT issuers are required",
		},
		{
			name:    "empty issuer list",
			config:  Config{TrustedJWTIssuers: "[]"},
			wantErr: "trusted JWT issuers are required",
		},
		{
			name:    "malformed JSON",
			config:  Config{TrustedJWTIssuers: `{"issuer":`},
			wantErr: "parse trusted JWT issuers",
		},
		{
			name:    "missing audience",
			config:  Config{TrustedJWTIssuers: `[{"issuer":"https://issuer.example.org","jwksUrl":"https://issuer.example.org/keys"}]`},
			wantErr: "issuer, audience and jwksUrl are required",
		},
		{
			name:    "public HTTP JWKS URL",
			config:  Config{TrustedJWTIssuers: `[{"issuer":"https://issuer.example.org","audience":"maestro","jwksUrl":"http://issuer.example.org/keys"}]`},
			wantErr: "JWKS URL must use HTTPS",
		},
		{
			name:   "in-cluster HTTP JWKS URL",
			config: Config{TrustedJWTIssuers: `[{"issuer":"https://maestro.example.org/auth/dex","audience":"maestro","jwksUrl":"http://dex.maestro.svc:5556/auth/dex/keys"}]`},
		},
		{
			name:    "duplicate issuer",
			config:  Config{TrustedJWTIssuers: `[{"issuer":"https://issuer.example.org","audience":"maestro","jwksUrl":"https://issuer.example.org/keys"},{"issuer":"https://issuer.example.org","audience":"other","jwksUrl":"https://issuer.example.org/keys"}]`},
			wantErr: `trusted JWT issuer 1: issuer "https://issuer.example.org" is already listed`,
		},
		{
			name:   "ignored without NVProxy or OIDC",
			config: Config{DisableNVProxy: true, TrustedJWTIssuers: `{"issuer":`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewChain(t.Context(), tt.config, slogt.New(t))
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("NewChain() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("NewChain() error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestNewChainOIDCConfiguration(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		chain, err := NewChain(t.Context(), Config{DisableNVProxy: true}, slogt.New(t))
		if err != nil {
			t.Fatal(err)
		}
		if len(chain) != 0 {
			t.Fatalf("provider count = %d, want 0", len(chain))
		}
	})

	t.Run("enabled before NVProxy", func(t *testing.T) {
		chain, err := NewChain(t.Context(), Config{
			EnableOIDC:        true,
			TrustedJWTIssuers: trustedIssuersJSON(t, newTestIssuer(t)),
		}, slogt.New(t))
		if err != nil {
			t.Fatal(err)
		}
		if len(chain) != 2 {
			t.Fatalf("provider count = %d, want 2", len(chain))
		}
		if _, ok := chain[0].(*oidcBearer); !ok {
			t.Fatalf("first provider = %T, want *oidcBearer", chain[0])
		}
		if _, ok := chain[1].(nvProxy); !ok {
			t.Fatalf("second provider = %T, want NVProxy", chain[1])
		}
	})
}

func TestDexOIDCRouting(t *testing.T) {
	// The foreign issuer is the trusted OIDC issuer.
	newChain := func(t *testing.T, enableOIDC bool, logger *slog.Logger) (Chain, *mockoidc.Server, *mockoidc.Server) {
		t.Helper()

		dex := mockoidc.New(mockoidc.Config{ClientID: "dex-client"})
		t.Cleanup(dex.Close)
		foreign := newTestIssuer(t)
		chain, err := NewChain(t.Context(), Config{
			DexIssuerURL:      dex.IssuerURL(),
			DexClientID:       "dex-client",
			DisableNVProxy:    true,
			EnableOIDC:        enableOIDC,
			TrustedJWTIssuers: trustedIssuersJSON(t, foreign),
		}, logger)
		if err != nil {
			t.Fatalf("NewChain() error = %v", err)
		}
		return chain, dex, foreign
	}

	t.Run("foreign issuer bypasses Dex validation", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		chain, dex, foreign := newChain(t, true, logger)
		rawToken := makeTestToken(t, foreign, jwt.MapClaims{
			"email": "service@example.com",
			"exp":   time.Now().Add(time.Hour).Unix(),
		})

		for range 2 {
			request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
			request.Header.Set("Authorization", "Bearer "+rawToken)
			authn := chain.Authenticate(request)
			if authn == nil || authn.Mechanism != nameOIDCBearer {
				t.Fatalf("Authenticate() = %+v, want OIDC bearer authentication", authn)
			}
		}
		if got := dex.JWKSRequestCount(); got != 0 {
			t.Errorf("Dex JWKS requests = %d, want 0", got)
		}
		if strings.Contains(logs.String(), "level=WARN") {
			t.Errorf("logs = %q, want no warning", logs.String())
		}
		if !strings.Contains(logs.String(), `level=DEBUG msg="bearer token is not issued by Dex; trying OIDC provider next"`) {
			t.Errorf("logs = %q, want non-Dex routing debug message", logs.String())
		}
	})

	t.Run("unverified foreign token gets no identity", func(t *testing.T) {
		chain, dex, foreign := newChain(t, true, slogt.New(t))
		request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
		request.Header.Set("Authorization", "Bearer "+forgeTestToken(t, jwt.MapClaims{
			"iss":    foreign.IssuerURL(),
			"aud":    testTrustedAudience,
			"email":  "admin@example.com",
			"groups": []any{"site-admins"},
			"exp":    time.Now().Add(time.Hour).Unix(),
		}))

		if authn := chain.Authenticate(request); authn != nil {
			t.Fatalf("Authenticate() = %+v, want rejected credential", authn)
		}
		if got := dex.JWKSRequestCount(); got != 0 {
			t.Errorf("Dex JWKS requests = %d, want 0", got)
		}
	})

	t.Run("Dex issuer uses Dex validation", func(t *testing.T) {
		chain, dex, _ := newChain(t, true, slogt.New(t))
		rawToken, err := dex.SignToken(jwt.MapClaims{
			"iss":   dex.IssuerURL(),
			"sub":   "user",
			"aud":   "dex-client",
			"email": "user@example.com",
			"exp":   time.Now().Add(time.Hour).Unix(),
		})
		if err != nil {
			t.Fatalf("SignToken() error = %v", err)
		}
		request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
		request.Header.Set("Authorization", "Bearer "+rawToken)

		authn := chain.Authenticate(request)
		if authn == nil || authn.Mechanism != nameDex {
			t.Fatalf("Authenticate() = %+v, want Dex authentication", authn)
		}
		if got := dex.JWKSRequestCount(); got != 1 {
			t.Errorf("Dex JWKS requests = %d, want 1", got)
		}
	})

	t.Run("Dex issuer validation failure does not fall through to OIDC", func(t *testing.T) {
		chain, dex, foreign := newChain(t, true, slogt.New(t))
		rawToken, err := foreign.SignToken(jwt.MapClaims{
			"iss":   dex.IssuerURL(),
			"email": "service@example.com",
		})
		if err != nil {
			t.Fatalf("SignToken() error = %v", err)
		}
		request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
		request.Header.Set("Authorization", "Bearer "+rawToken)

		if authn := chain.Authenticate(request); authn != nil {
			t.Fatalf("Authenticate() = %+v, want rejected Dex credential", authn)
		}
		if got := dex.JWKSRequestCount(); got != 1 {
			t.Errorf("Dex JWKS requests = %d, want 1", got)
		}
	})

	t.Run("complete rejection logs one final warning", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		chain, _, _ := newChain(t, true, logger)
		request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
		request.Header.Set("Authorization", "Bearer not-a-jwt")

		if authn := chain.Authenticate(request); authn != nil {
			t.Fatalf("Authenticate() = %+v, want rejected credential", authn)
		}
		if got := strings.Count(logs.String(), "level=WARN"); got != 1 {
			t.Fatalf("warning count = %d, want 1; logs = %q", got, logs.String())
		}
		if !strings.Contains(logs.String(), "OIDC bearer authentication failed") {
			t.Errorf("logs = %q, want final OIDC rejection warning", logs.String())
		}
	})

	t.Run("Dex rejection without OIDC still warns", func(t *testing.T) {
		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
		chain, _, _ := newChain(t, false, logger)
		request := httptest.NewRequest(http.MethodGet, "/scripts", nil)
		request.Header.Set("Authorization", "Bearer not-a-jwt")

		if authn := chain.Authenticate(request); authn != nil {
			t.Fatalf("Authenticate() = %+v, want rejected credential", authn)
		}
		if !strings.Contains(logs.String(), "dex token validation failed") {
			t.Errorf("logs = %q, want Dex rejection warning", logs.String())
		}
	})
}
