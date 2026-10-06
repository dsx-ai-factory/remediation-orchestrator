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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

const (
	testTeleportIssuer   = "teleport.example.com"
	testTeleportAudience = "http://maestro.example.com:80"
)

type testJSONWebKey struct {
	KTY string `json:"kty"`
	KID string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	CRV string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

type teleportTestKeys struct {
	mu       sync.Mutex
	requests int
	keys     []testJSONWebKey
	server   *httptest.Server
}

func newTeleportTestKeys(t *testing.T) *teleportTestKeys {
	t.Helper()
	keys := &teleportTestKeys{}
	keys.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		keys.mu.Lock()
		defer keys.mu.Unlock()
		keys.requests++
		_ = json.NewEncoder(w).Encode(struct {
			Keys []testJSONWebKey `json:"keys"`
		}{Keys: keys.keys})
	}))
	t.Cleanup(keys.server.Close)
	return keys
}

func (k *teleportTestKeys) setRSA(kid string, key *rsa.PublicKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys = []testJSONWebKey{{
		KTY: "RSA",
		KID: kid,
		Use: "sig",
		Alg: "RS256",
		N:   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}
}

func (k *teleportTestKeys) setECDSA(kid string, key *ecdsa.PublicKey) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.keys = []testJSONWebKey{{
		KTY: "EC",
		KID: kid,
		Use: "sig",
		Alg: "ES256",
		CRV: "P-256",
		X:   base64.RawURLEncoding.EncodeToString(key.X.FillBytes(make([]byte, 32))),
		Y:   base64.RawURLEncoding.EncodeToString(key.Y.FillBytes(make([]byte, 32))),
	}}
}

func (k *teleportTestKeys) requestCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.requests
}

func newTestTeleport(t *testing.T, keys *teleportTestKeys) *Teleport {
	t.Helper()
	teleport, err := NewTeleport(TeleportConfig{
		Issuer:     testTeleportIssuer,
		Audience:   testTeleportAudience,
		JWKSURL:    keys.server.URL,
		HTTPClient: keys.server.Client(),
	}, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTeleport() error = %v", err)
	}
	return teleport
}

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	return key
}

func newECDSAKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey() error = %v", err)
	}
	return key
}

func makeTeleportToken(t *testing.T, kid string, method jwt.SigningMethod, key any, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = kid
	raw, err := token.SignedString(key)
	if err != nil {
		t.Fatalf("SignedString() error = %v", err)
	}
	return raw
}

func validTeleportClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss": testTeleportIssuer,
		"aud": testTeleportAudience,
		"sub": "user@example.com",
		"exp": now.Add(time.Hour).Unix(),
		"nbf": now.Add(-time.Minute).Unix(),
		"roles": []string{
			"maestro-script-uploader",
		},
		"traits": map[string]any{
			"name":   []any{"Example User"},
			"groups": []any{"readers", "maestro-admins"},
		},
	}
}

func authenticateTeleport(t *testing.T, teleport *Teleport, raw string) (*token.Authentication, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if raw != "" {
		req.Header.Set(teleportAssertionHeader, raw)
	}
	return teleport.Authenticate(req)
}

func TestTeleportAuthenticateRS256(t *testing.T) {
	keys := newTeleportTestKeys(t)
	key := newRSAKey(t)
	keys.setRSA("key-1", &key.PublicKey)
	raw := makeTeleportToken(t, "key-1", jwt.SigningMethodRS256, key, validTeleportClaims())

	authn, recognized := authenticateTeleport(t, newTestTeleport(t, keys), raw)
	if !recognized || authn == nil || authn.Claims == nil {
		t.Fatal("Authenticate() did not return validated claims")
	}
	if authn.Claims.Subject != "user@example.com" || authn.Claims.Email != "user@example.com" {
		t.Errorf("identity = %+v, want subject and email user@example.com", authn.Claims)
	}
	if authn.Claims.Name != "Example User" {
		t.Errorf("Name = %q, want Example User", authn.Claims.Name)
	}
	if len(authn.Claims.Groups) != 2 || authn.Claims.Groups[1] != "maestro-admins" {
		t.Errorf("Groups = %v, want Teleport traits.groups", authn.Claims.Groups)
	}
	if len(authn.Claims.Roles) != 1 || authn.Claims.Roles[0] != "maestro-script-uploader" {
		t.Errorf("Roles = %v, want Teleport roles claim", authn.Claims.Roles)
	}
	if authn.RawToken != raw || authn.Mechanism != nameTeleport || authn.AuthHeader != "" {
		t.Errorf("Authentication metadata = %+v", authn)
	}
}

func TestTeleportAuthenticateES256(t *testing.T) {
	keys := newTeleportTestKeys(t)
	key := newECDSAKey(t)
	keys.setECDSA("key-1", &key.PublicKey)
	raw := makeTeleportToken(t, "key-1", jwt.SigningMethodES256, key, validTeleportClaims())

	authn, recognized := authenticateTeleport(t, newTestTeleport(t, keys), raw)
	if !recognized || authn == nil || authn.Claims == nil {
		t.Fatalf("Authenticate() = %+v, %v, want validated ES256 claims", authn, recognized)
	}
}

func TestTeleportAuthenticateRejectsInvalidClaims(t *testing.T) {
	keys := newTeleportTestKeys(t)
	key := newRSAKey(t)
	keys.setRSA("key-1", &key.PublicKey)
	teleport := newTestTeleport(t, keys)
	now := time.Now()

	tests := []struct {
		name  string
		alter func(jwt.MapClaims)
	}{
		{name: "issuer", alter: func(c jwt.MapClaims) { c["iss"] = "other.example.com" }},
		{name: "audience", alter: func(c jwt.MapClaims) { c["aud"] = "other-audience" }},
		{name: "expired", alter: func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() }},
		{name: "not before", alter: func(c jwt.MapClaims) { c["nbf"] = now.Add(10 * time.Minute).Unix() }},
		{name: "subject", alter: func(c jwt.MapClaims) { delete(c, "sub") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			claims := validTeleportClaims()
			test.alter(claims)
			raw := makeTeleportToken(t, "key-1", jwt.SigningMethodRS256, key, claims)
			authn, recognized := authenticateTeleport(t, teleport, raw)
			if !recognized || authn != nil {
				t.Fatalf("Authenticate() = %+v, %v, want recognized rejection", authn, recognized)
			}
		})
	}
}

func TestTeleportAuthenticateRejectsSignatureAndAlgorithms(t *testing.T) {
	keys := newTeleportTestKeys(t)
	key := newRSAKey(t)
	keys.setRSA("key-1", &key.PublicKey)
	teleport := newTestTeleport(t, keys)

	wrongKey := newRSAKey(t)
	wrongSignature := makeTeleportToken(t, "key-1", jwt.SigningMethodRS256, wrongKey, validTeleportClaims())
	if authn, recognized := authenticateTeleport(t, teleport, wrongSignature); !recognized || authn != nil {
		t.Fatalf("wrong signature result = %+v, %v, want recognized rejection", authn, recognized)
	}

	hmac := jwt.NewWithClaims(jwt.SigningMethodHS256, validTeleportClaims())
	hmac.Header["kid"] = "key-1"
	rawHMAC, err := hmac.SignedString([]byte("test-secret"))
	if err != nil {
		t.Fatalf("signing HS256 token: %v", err)
	}
	if authn, recognized := authenticateTeleport(t, teleport, rawHMAC); !recognized || authn != nil {
		t.Fatalf("HS256 result = %+v, %v, want recognized rejection", authn, recognized)
	}

	none := jwt.NewWithClaims(jwt.SigningMethodNone, validTeleportClaims())
	none.Header["kid"] = "key-1"
	rawNone, err := none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatalf("signing alg=none token: %v", err)
	}
	if authn, recognized := authenticateTeleport(t, teleport, rawNone); !recognized || authn != nil {
		t.Fatalf("alg=none result = %+v, %v, want recognized rejection", authn, recognized)
	}
}

func TestTeleportJWKSCacheAndRotation(t *testing.T) {
	keys := newTeleportTestKeys(t)
	firstKey := newRSAKey(t)
	keys.setRSA("key-1", &firstKey.PublicKey)
	teleport := newTestTeleport(t, keys)

	firstToken := makeTeleportToken(t, "key-1", jwt.SigningMethodRS256, firstKey, validTeleportClaims())
	if authn, _ := authenticateTeleport(t, teleport, firstToken); authn == nil {
		t.Fatal("first key was not accepted")
	}
	if authn, _ := authenticateTeleport(t, teleport, firstToken); authn == nil {
		t.Fatal("cached key was not accepted")
	}
	if got := keys.requestCount(); got != 1 {
		t.Fatalf("JWKS requests = %d, want 1 cached request", got)
	}

	rotatedKey := newRSAKey(t)
	keys.setRSA("key-2", &rotatedKey.PublicKey)
	rotatedToken := makeTeleportToken(t, "key-2", jwt.SigningMethodRS256, rotatedKey, validTeleportClaims())
	if authn, _ := authenticateTeleport(t, teleport, rotatedToken); authn == nil {
		t.Fatal("rotated key was not accepted")
	}
	if got := keys.requestCount(); got != 2 {
		t.Fatalf("JWKS requests = %d, want refresh for rotated key", got)
	}
}

func TestTeleportJWKSRejectsHTTPSRedirectToHTTP(t *testing.T) {
	redirectServer := httptest.NewTLSServer(http.RedirectHandler("http://example.com/.well-known/jwks.json", http.StatusFound))
	t.Cleanup(redirectServer.Close)
	teleport, err := NewTeleport(TeleportConfig{
		Issuer:     testTeleportIssuer,
		Audience:   testTeleportAudience,
		JWKSURL:    redirectServer.URL,
		HTTPClient: redirectServer.Client(),
	}, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTeleport() error = %v", err)
	}
	key := newRSAKey(t)
	raw := makeTeleportToken(t, "key-1", jwt.SigningMethodRS256, key, validTeleportClaims())

	authn, recognized := authenticateTeleport(t, teleport, raw)
	if !recognized || authn != nil {
		t.Fatalf("Authenticate() = %+v, %v, want rejected redirect", authn, recognized)
	}
}

func TestTeleportAuthenticateNoHeader(t *testing.T) {
	keys := newTeleportTestKeys(t)
	if authn, recognized := authenticateTeleport(t, newTestTeleport(t, keys), ""); recognized || authn != nil {
		t.Errorf("Authenticate() = %+v, %v, want no match", authn, recognized)
	}
}

func TestTeleportInvalidAssertionStopsProviderChain(t *testing.T) {
	keys := newTeleportTestKeys(t)
	teleport := newTestTeleport(t, keys)
	chain := Chain{
		teleport,
		stubProvider{auth: authWithEmail("fallback@example.com"), recognized: true},
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(teleportAssertionHeader, "invalid-token")

	if authn := chain.Authenticate(req); authn != nil {
		t.Fatalf("Authenticate() = %+v, want rejected Teleport assertion", authn)
	}
}
