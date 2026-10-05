// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssaauth

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testScope = "example-scope"

// basicAuthRecorder is a token endpoint that records the HTTP Basic
// credentials it was called with and counts mints.
type basicAuthRecorder struct {
	mints    int
	lastUser string
	lastPass string
	lastForm map[string][]string
}

func tokenServer(t *testing.T, rec *basicAuthRecorder, expiresIn int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("ParseForm: %v", err)
		}
		user, pass, _ := r.BasicAuth()
		rec.mints++
		rec.lastUser = user
		rec.lastPass = pass
		rec.lastForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"tok-%d","expires_in":%d,"token_type":"Bearer"}`, rec.mints, expiresIn)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestValidate(t *testing.T) {
	base := Config{TokenURL: "https://ssa.example.com/token", ClientID: "id", Scope: testScope, ClientSecret: "s"}

	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{name: "inline secret", mutate: func(*Config) {}},
		{name: "file secret", mutate: func(c *Config) { c.ClientSecret = ""; c.ClientSecretPath = "/run/secret" }},
		{name: "both secrets", mutate: func(c *Config) { c.ClientSecretPath = "/run/secret" }, wantErr: true},
		{name: "neither secret", mutate: func(c *Config) { c.ClientSecret = "" }, wantErr: true},
		{name: "missing token url", mutate: func(c *Config) { c.TokenURL = "" }, wantErr: true},
		{name: "missing client id", mutate: func(c *Config) { c.ClientID = "" }, wantErr: true},
		{name: "missing scope", mutate: func(c *Config) { c.Scope = "" }, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			tt.mutate(&cfg)
			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %t", err, tt.wantErr)
			}
			if _, nErr := NewTokenSource(cfg); (nErr != nil) != tt.wantErr {
				t.Fatalf("NewTokenSource() error = %v, wantErr %t", nErr, tt.wantErr)
			}
		})
	}
}

func TestTokenInlineSecret(t *testing.T) {
	rec := &basicAuthRecorder{}
	srv := tokenServer(t, rec, 3600)

	ts, err := NewTokenSource(Config{
		TokenURL:     srv.URL,
		ClientID:     "id",
		ClientSecret: "inline-secret",
		Scope:        testScope,
	})
	if err != nil {
		t.Fatalf("NewTokenSource: %v", err)
	}

	got, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if got != "tok-1" {
		t.Errorf("token = %q, want tok-1", got)
	}
	if rec.lastUser != "id" || rec.lastPass != "inline-secret" {
		t.Errorf("basic auth = %q/%q, want id/inline-secret", rec.lastUser, rec.lastPass)
	}
	if grant := rec.lastForm["grant_type"]; len(grant) != 1 || grant[0] != "client_credentials" {
		t.Errorf("grant_type = %v, want [client_credentials]", grant)
	}
	if scope := rec.lastForm["scope"]; len(scope) != 1 || scope[0] != testScope {
		t.Errorf("scope = %v, want [%s]", scope, testScope)
	}
}

func TestTokenFileSecretRereadOnRotation(t *testing.T) {
	rec := &basicAuthRecorder{}
	srv := tokenServer(t, rec, 3600)

	secretPath := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secretPath, []byte("first-secret\n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	ts, err := NewTokenSource(Config{
		TokenURL:         srv.URL,
		ClientID:         "id",
		ClientSecretPath: secretPath,
		Scope:            testScope,
	})
	if err != nil {
		t.Fatalf("NewTokenSource: %v", err)
	}

	if _, err := ts.Token(context.Background()); err != nil {
		t.Fatalf("Token: %v", err)
	}
	if rec.lastPass != "first-secret" {
		t.Errorf("secret = %q, want first-secret (trailing newline trimmed)", rec.lastPass)
	}

	// Rotate the file and force a re-mint; the new content must be used.
	if err := os.WriteFile(secretPath, []byte("second-secret"), 0o600); err != nil {
		t.Fatalf("rotate secret: %v", err)
	}
	expireNow(ts)
	if _, err := ts.Token(context.Background()); err != nil {
		t.Fatalf("Token after rotation: %v", err)
	}
	if rec.lastPass != "second-secret" {
		t.Errorf("secret after rotation = %q, want second-secret", rec.lastPass)
	}
}

func TestTokenFileSecretErrors(t *testing.T) {
	rec := &basicAuthRecorder{}
	srv := tokenServer(t, rec, 3600)
	dir := t.TempDir()

	emptyPath := filepath.Join(dir, "empty")
	if err := os.WriteFile(emptyPath, []byte("  \n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	for _, tt := range []struct {
		name string
		path string
	}{
		{name: "missing file", path: filepath.Join(dir, "absent")},
		{name: "empty file", path: emptyPath},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ts, err := NewTokenSource(Config{
				TokenURL:         srv.URL,
				ClientID:         "id",
				ClientSecretPath: tt.path,
				Scope:            testScope,
			})
			if err != nil {
				t.Fatalf("NewTokenSource: %v", err)
			}
			if _, err := ts.Token(context.Background()); err == nil {
				t.Fatal("Token() error = nil, want error")
			}
		})
	}
}

func TestTokenCaching(t *testing.T) {
	rec := &basicAuthRecorder{}
	srv := tokenServer(t, rec, 3600)

	ts, err := NewTokenSource(Config{
		TokenURL:     srv.URL,
		ClientID:     "id",
		ClientSecret: "s",
		Scope:        testScope,
	})
	if err != nil {
		t.Fatalf("NewTokenSource: %v", err)
	}

	first, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	second, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token (cached): %v", err)
	}
	if first != second || rec.mints != 1 {
		t.Fatalf("mints = %d, tokens = %q/%q; want 1 mint and identical tokens", rec.mints, first, second)
	}

	// Once the refresh deadline passes, the cached token is discarded.
	expireNow(ts)
	third, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token (re-mint): %v", err)
	}
	if third == first || rec.mints != 2 {
		t.Fatalf("mints = %d, token = %q; want 2 mints and a fresh token", rec.mints, third)
	}
}

func TestTokenMintFailures(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{
			name: "non-200 status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"error":"invalid_client"}`)
			},
		},
		{
			name: "empty access token",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token":"","expires_in":3600}`)
			},
		},
		{
			name: "non-positive expires_in",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"access_token":"t","expires_in":0}`)
			},
		},
		{
			name: "undecodable body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `not json`)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			t.Cleanup(srv.Close)

			ts, err := NewTokenSource(Config{
				TokenURL:     srv.URL,
				ClientID:     "id",
				ClientSecret: "s",
				Scope:        testScope,
			})
			if err != nil {
				t.Fatalf("NewTokenSource: %v", err)
			}
			if _, err := ts.Token(context.Background()); err == nil {
				t.Fatal("Token() error = nil, want error")
			}
		})
	}
}

// TestTokenShortTTLStillCaches guards the clamp: a token whose lifetime is
// shorter than refreshLead would otherwise be considered stale at mint time,
// making every call mint again.
func TestTokenShortTTLStillCaches(t *testing.T) {
	rec := &basicAuthRecorder{}
	srv := tokenServer(t, rec, 10)

	ts, err := NewTokenSource(Config{
		TokenURL:     srv.URL,
		ClientID:     "id",
		ClientSecret: "s",
		Scope:        testScope,
	})
	if err != nil {
		t.Fatalf("NewTokenSource: %v", err)
	}

	first, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	second, err := ts.Token(context.Background())
	if err != nil {
		t.Fatalf("Token (cached): %v", err)
	}
	if first != second || rec.mints != 1 {
		t.Fatalf("mints = %d, tokens = %q/%q; want 1 mint and identical tokens", rec.mints, first, second)
	}
}

// expireNow moves the cached refresh deadline into the past without sleeping.
func expireNow(ts *TokenSource) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	ts.tokenRefresh = time.Now().Add(-time.Second)
}
