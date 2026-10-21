// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package vaultssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeVault is an httptest server implementing the three Vault endpoints the
// package calls: JWT login, SSH sign, and the CA config read. It signs
// requests with its own CA so tests can verify the returned certificate chains
// to it.
type fakeVault struct {
	t        *testing.T
	server   *httptest.Server
	caSigner ssh.Signer

	logins  atomic.Int64
	signs   atomic.Int64
	caReads atomic.Int64

	leaseSecs int
	// signStatus and caStatus replace the success response with that status
	// and signBody, so tests can exercise the error and token-invalidation
	// paths.
	signStatus int
	signBody   string
	caStatus   int
	// loginToken, signedKey, and caConfigKey override the corresponding
	// response fields when non-nil, so tests can exercise the empty-value
	// and malformed-value guards.
	loginToken  *string
	signedKey   *string
	caConfigKey *string
}

func newFakeVault(t *testing.T) *fakeVault {
	t.Helper()
	_, caKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caSigner, err := ssh.NewSignerFromKey(caKey)
	if err != nil {
		t.Fatalf("build CA signer: %v", err)
	}
	fv := &fakeVault{t: t, caSigner: caSigner, leaseSecs: 3600, signStatus: http.StatusOK, caStatus: http.StatusOK}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/jwt/testcluster/login", fv.handleLogin)
	mux.HandleFunc("/v1/ssh/screening/sign/tester", fv.handleSign)
	mux.HandleFunc("/v1/ssh/host-screening/config/ca", fv.handleCAConfig)
	fv.server = httptest.NewServer(mux)
	t.Cleanup(fv.server.Close)
	return fv
}

func (fv *fakeVault) config() Config {
	return Config{
		Addr:                    fv.server.URL,
		Namespace:               "test-namespace",
		AuthMountPath:           "jwt/testcluster",
		AuthRole:                "test-role",
		ServiceAccountTokenPath: writeTempToken(fv.t, "test-sa-jwt"),
		Mount:                   "ssh/screening",
		SSHRole:                 "tester",
	}
}

func (fv *fakeVault) handleLogin(w http.ResponseWriter, r *http.Request) {
	fv.logins.Add(1)
	if got := r.Header.Get("X-Vault-Namespace"); got != "test-namespace" {
		fv.t.Errorf("login namespace header = %q", got)
	}
	var req map[string]string
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fv.t.Errorf("decode login request: %v", err)
	}
	if req["role"] != "test-role" || req["jwt"] != "test-sa-jwt" {
		fv.t.Errorf("unexpected login request: %v", req)
	}
	token := "test-vault-token"
	if fv.loginToken != nil {
		token = *fv.loginToken
	}
	writeJSON(w, map[string]any{
		"auth": map[string]any{"client_token": token, "lease_duration": fv.leaseSecs},
	})
}

func (fv *fakeVault) handleSign(w http.ResponseWriter, r *http.Request) {
	fv.signs.Add(1)
	if got := r.Header.Get("X-Vault-Token"); got != "test-vault-token" {
		fv.t.Errorf("sign token header = %q", got)
	}
	if fv.signStatus != http.StatusOK {
		w.WriteHeader(fv.signStatus)
		_, _ = w.Write([]byte(fv.signBody))
		return
	}
	if fv.signedKey != nil {
		writeJSON(w, map[string]any{"data": map[string]any{"signed_key": *fv.signedKey}})
		return
	}
	var req map[string]string
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fv.t.Errorf("decode sign request: %v", err)
	}
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req["public_key"]))
	if err != nil {
		fv.t.Errorf("parse submitted public key: %v", err)
		return
	}
	cert := &ssh.Certificate{
		Key:             pub,
		Serial:          1,
		CertType:        ssh.UserCert,
		KeyId:           "vaultssh-test",
		ValidPrincipals: strings.Split(req["valid_principals"], ","),
		ValidAfter:      uint64(time.Now().Add(-time.Minute).Unix()),
		ValidBefore:     uint64(time.Now().Add(time.Hour).Unix()),
		Permissions:     ssh.Permissions{Extensions: map[string]string{"permit-pty": ""}},
	}
	if err := cert.SignCert(rand.Reader, fv.caSigner); err != nil {
		fv.t.Errorf("sign certificate: %v", err)
		return
	}
	writeJSON(w, map[string]any{
		"data": map[string]any{"signed_key": string(ssh.MarshalAuthorizedKey(cert))},
	})
}

func (fv *fakeVault) handleCAConfig(w http.ResponseWriter, r *http.Request) {
	fv.caReads.Add(1)
	if r.Method != http.MethodGet {
		fv.t.Errorf("config/ca method = %q, want GET", r.Method)
	}
	if got := r.Header.Get("X-Vault-Namespace"); got != "test-namespace" {
		fv.t.Errorf("config/ca namespace header = %q", got)
	}
	if got := r.Header.Get("X-Vault-Token"); got != "test-vault-token" {
		fv.t.Errorf("config/ca token header = %q", got)
	}
	if got := r.Header.Get("Content-Type"); got != "" {
		fv.t.Errorf("config/ca Content-Type header = %q, want none for GET", got)
	}
	if fv.caStatus != http.StatusOK {
		w.WriteHeader(fv.caStatus)
		return
	}
	key := string(ssh.MarshalAuthorizedKey(fv.caSigner.PublicKey()))
	if fv.caConfigKey != nil {
		key = *fv.caConfigKey
	}
	writeJSON(w, map[string]any{
		"data": map[string]any{"public_key": key},
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func writeTempToken(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(contents+"\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	return path
}

func TestConfigValidate(t *testing.T) {
	valid := Config{Addr: "https://vault.example", AuthMountPath: "jwt/c", AuthRole: "r", Mount: "ssh/m", SSHRole: "s"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	tests := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing addr", func(c *Config) { c.Addr = "" }},
		{"missing auth mount", func(c *Config) { c.AuthMountPath = "" }},
		{"missing auth role", func(c *Config) { c.AuthRole = "" }},
		{"missing mount", func(c *Config) { c.Mount = "" }},
		{"missing ssh role", func(c *Config) { c.SSHRole = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Error("expected validation error, got nil")
			}
		})
	}
}

func TestConfigValidateAddrScheme(t *testing.T) {
	base := Config{AuthMountPath: "jwt/c", AuthRole: "r", Mount: "ssh/m", SSHRole: "s"}
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{"https accepted", "https://vault.example", false},
		{"http loopback ip accepted", "http://127.0.0.1:8200", false},
		{"http localhost accepted", "http://localhost:8200", false},
		{"http remote host rejected", "http://vault.example", true},
		{"non-http scheme rejected", "ftp://vault.example", true},
		{"https without a host rejected", "https:///vault", true},
		{"scheme-only addr rejected", "https://", true},
		{"bare host without scheme rejected", "vault.example:8200", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			cfg.Addr = tt.addr
			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDefaultServiceAccountTokenPathApplied(t *testing.T) {
	fv := newFakeVault(t)
	cfg := fv.config()
	cfg.ServiceAccountTokenPath = ""
	src, err := NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if got := src.cfg.ServiceAccountTokenPath; got != defaultServiceAccountTokenPath {
		t.Errorf("ServiceAccountTokenPath = %q, want default %q", got, defaultServiceAccountTokenPath)
	}
}

func TestDefaultRequestTimeoutApplied(t *testing.T) {
	fv := newFakeVault(t)
	cfg := fv.config()
	src, err := NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if got := src.httpClient.Timeout; got != defaultRequestTimeout {
		t.Errorf("timeout = %v, want default %v", got, defaultRequestTimeout)
	}

	cfg.RequestTimeout = 5 * time.Second
	src, err = NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if got := src.httpClient.Timeout; got != 5*time.Second {
		t.Errorf("timeout = %v, want the configured 5s", got)
	}
}

func TestSignReturnsCertificateForPrincipal(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}

	signer, err := src.IssueCertificateSigner(context.Background(), "maestro")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	cert, ok := signer.PublicKey().(*ssh.Certificate)
	if !ok {
		t.Fatalf("signer public key is %T, want *ssh.Certificate", signer.PublicKey())
	}
	if len(cert.ValidPrincipals) != 1 || cert.ValidPrincipals[0] != "maestro" {
		t.Errorf("cert principals = %v, want [maestro]", cert.ValidPrincipals)
	}
	checker := &ssh.CertChecker{
		IsUserAuthority: func(auth ssh.PublicKey) bool {
			return string(auth.Marshal()) == string(fv.caSigner.PublicKey().Marshal())
		},
	}
	if err := checker.CheckCert("maestro", cert); err != nil {
		t.Errorf("certificate does not verify against the fake CA: %v", err)
	}
}

func TestSignCachesVaultTokenAndMintsFreshKeys(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}

	first, err := src.IssueCertificateSigner(context.Background(), "maestro")
	if err != nil {
		t.Fatalf("first Sign: %v", err)
	}
	second, err := src.IssueCertificateSigner(context.Background(), "maestro")
	if err != nil {
		t.Fatalf("second Sign: %v", err)
	}
	if got := fv.logins.Load(); got != 1 {
		t.Errorf("logins = %d, want 1 (token should be cached)", got)
	}
	if got := fv.signs.Load(); got != 2 {
		t.Errorf("signs = %d, want 2", got)
	}
	firstKey := first.PublicKey().(*ssh.Certificate).Key.Marshal()
	secondKey := second.PublicKey().(*ssh.Certificate).Key.Marshal()
	if string(firstKey) == string(secondKey) {
		t.Error("consecutive Sign calls reused a key pair; each dial must get a fresh one")
	}
}

func TestSignRequiresPrincipal(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, err := src.IssueCertificateSigner(context.Background(), ""); err == nil {
		t.Error("expected error for empty principal, got nil")
	}
}

func TestSignRejectsPrincipalWithCommaOrWhitespace(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	// A comma would request a second principal via Vault's comma-separated
	// valid_principals; whitespace is never a valid principal.
	for _, principal := range []string{"maestro,root", "maestro root", "maestro\t", "maestro\n"} {
		if _, err := src.IssueCertificateSigner(context.Background(), principal); err == nil {
			t.Errorf("Sign(%q) = nil error, want rejection", principal)
		}
	}
}

func TestSignSurfacesVaultErrorWithBoundedBody(t *testing.T) {
	fv := newFakeVault(t)
	fv.signStatus = http.StatusForbidden
	fv.signBody = strings.Repeat("x", 4096)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil {
		t.Fatal("expected error from 403 sign response, got nil")
	}
	if !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("error missing status code: %v", err)
	}
	if len(err.Error()) > 1024 {
		t.Errorf("error body not bounded: %d bytes", len(err.Error()))
	}
}

func TestSignRejectsEmptySignedKey(t *testing.T) {
	fv := newFakeVault(t)
	empty := ""
	fv.signedKey = &empty
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	// The message matters: without the explicit guard an empty body would
	// surface as an opaque key-parse failure instead of naming the cause.
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "empty signed_key") {
		t.Errorf("expected empty signed_key error, got %v", err)
	}
}

func TestSignRejectsMalformedSignedKey(t *testing.T) {
	fv := newFakeVault(t)
	garbage := "not an authorized key"
	fv.signedKey = &garbage
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "parse signed_key") {
		t.Errorf("Sign error = %v, want a signed_key parse failure", err)
	}
}

func TestSignRejectsPlainKeyFromNonCARole(t *testing.T) {
	// A role with key_type other than "ca" answers with a bare public key. The
	// error must name ssh_role so the misconfiguration is actionable.
	fv := newFakeVault(t)
	plain := string(ssh.MarshalAuthorizedKey(fv.caSigner.PublicKey()))
	fv.signedKey = &plain
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "not an SSH certificate") {
		t.Fatalf("Sign error = %v, want a non-certificate failure", err)
	}
	if !strings.Contains(err.Error(), "tester") {
		t.Errorf("error does not name the ssh_role: %v", err)
	}
}

func TestSignDropsRevokedTokenAndLogsInAgain(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, signErr := src.IssueCertificateSigner(context.Background(), "maestro"); signErr != nil {
		t.Fatalf("first Sign: %v", signErr)
	}

	// Revoke: the sign endpoint starts returning 403 for the cached token.
	fv.signStatus = http.StatusForbidden
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	var respErr *ResponseError
	if !errors.As(err, &respErr) || respErr.StatusCode != http.StatusForbidden {
		t.Fatalf("Sign error = %v, want *ResponseError with status 403", err)
	}

	// Recovery: the next Sign must log in again rather than reuse the dead
	// token until tokenRefresh.
	fv.signStatus = http.StatusOK
	if _, err := src.IssueCertificateSigner(context.Background(), "maestro"); err != nil {
		t.Fatalf("Sign after revocation: %v", err)
	}
	if got := fv.logins.Load(); got != 2 {
		t.Errorf("logins = %d, want 2 (403 must invalidate the cached token)", got)
	}
}

func TestSignRefusesRedirect(t *testing.T) {
	// Following a redirect would replay the login body, which carries the
	// pod's service-account token, to whatever host the response names.
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example"+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirecting.Close)

	cfg := newFakeVault(t).config()
	cfg.Addr = redirecting.URL
	src, err := NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "refusing redirect") {
		t.Errorf("Sign error = %v, want a refused redirect", err)
	}
}

func TestCAPublicKeyReturnsAuthorizedKey(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}

	key, err := src.CAPublicKey(context.Background(), "ssh/host-screening")
	if err != nil {
		t.Fatalf("CAPublicKey: %v", err)
	}
	if got := fv.logins.Load(); got != 1 {
		t.Errorf("logins = %d, want 1 (read must authenticate)", got)
	}
	if got := fv.caReads.Load(); got != 1 {
		t.Errorf("CA reads = %d, want 1", got)
	}
	want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(fv.caSigner.PublicKey())))
	if key != want {
		t.Errorf("CAPublicKey = %q, want %q", key, want)
	}
}

func TestCAPublicKeyRequiresMount(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, err := src.CAPublicKey(context.Background(), ""); err == nil {
		t.Error("expected error for empty mount, got nil")
	}
}

func TestCAPublicKeyRejectsEmptyAndMalformedKeys(t *testing.T) {
	for name, served := range map[string]string{"empty": "", "malformed": "not an authorized key"} {
		t.Run(name, func(t *testing.T) {
			fv := newFakeVault(t)
			fv.caConfigKey = &served
			src, err := NewSignerSource(fv.config())
			if err != nil {
				t.Fatalf("NewSignerSource: %v", err)
			}
			if _, err := src.CAPublicKey(context.Background(), "ssh/host-screening"); err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestCAPublicKeyDropsRevokedTokenAndLogsInAgain(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, caErr := src.CAPublicKey(context.Background(), "ssh/host-screening"); caErr != nil {
		t.Fatalf("first CAPublicKey: %v", caErr)
	}

	fv.caStatus = http.StatusForbidden
	if _, caErr := src.CAPublicKey(context.Background(), "ssh/host-screening"); caErr == nil {
		t.Fatal("expected error from 403 config/ca response, got nil")
	}

	fv.caStatus = http.StatusOK
	if _, caErr := src.CAPublicKey(context.Background(), "ssh/host-screening"); caErr != nil {
		t.Fatalf("CAPublicKey after revocation: %v", caErr)
	}
	if got := fv.logins.Load(); got != 2 {
		t.Errorf("logins = %d, want 2 (403 must invalidate the cached token)", got)
	}
}

func TestLoginFailsWhenTokenFileMissing(t *testing.T) {
	fv := newFakeVault(t)
	cfg := fv.config()
	cfg.ServiceAccountTokenPath = filepath.Join(t.TempDir(), "absent")
	src, err := NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "read service account token") {
		t.Errorf("expected token-file read error, got %v", err)
	}
}

func TestLoginFailsWhenTokenFileEmpty(t *testing.T) {
	fv := newFakeVault(t)
	cfg := fv.config()
	cfg.ServiceAccountTokenPath = writeTempToken(t, "   ")
	src, err := NewSignerSource(cfg)
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "is empty") {
		t.Errorf("expected empty-token-file error, got %v", err)
	}
}

func TestLoginRejectsEmptyClientToken(t *testing.T) {
	fv := newFakeVault(t)
	empty := ""
	fv.loginToken = &empty
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	// Login must fail here rather than letting an unauthenticated sign call
	// go out with an empty X-Vault-Token header.
	_, err = src.IssueCertificateSigner(context.Background(), "maestro")
	if err == nil || !strings.Contains(err.Error(), "empty client_token") {
		t.Errorf("expected empty client_token error, got %v", err)
	}
	if got := fv.signs.Load(); got != 0 {
		t.Errorf("sign calls = %d, want 0 when login yields no token", got)
	}
}

func TestLoginRejectsNonPositiveLease(t *testing.T) {
	fv := newFakeVault(t)
	fv.leaseSecs = 0
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, err := src.IssueCertificateSigner(context.Background(), "maestro"); err == nil {
		t.Error("expected error for zero lease_duration, got nil")
	}
}

func TestSignLogsInAgainAfterRefreshDeadline(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, err := src.IssueCertificateSigner(context.Background(), "maestro"); err != nil {
		t.Fatalf("first Sign: %v", err)
	}
	// Move the refresh deadline into the past instead of waiting it out.
	src.tokenRefresh = time.Now().Add(-time.Second)
	if _, err := src.IssueCertificateSigner(context.Background(), "maestro"); err != nil {
		t.Fatalf("second Sign: %v", err)
	}
	if got := fv.logins.Load(); got != 2 {
		t.Errorf("logins = %d, want 2 (expired cache must log in again)", got)
	}
}

func TestTokenRefreshSchedule(t *testing.T) {
	tests := []struct {
		name      string
		leaseSecs int
		wantLead  time.Duration
	}{
		// Long lease: refresh refreshLead before expiry.
		{"long lease", 3600, refreshLead},
		// Short lease: refreshLead would already be stale at mint, so the
		// lead collapses to half the lifetime.
		{"short lease", 20, 10 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fv := newFakeVault(t)
			fv.leaseSecs = tt.leaseSecs
			src, err := NewSignerSource(fv.config())
			if err != nil {
				t.Fatalf("NewSignerSource: %v", err)
			}
			before := time.Now()
			if _, tokenErr := src.vaultToken(context.Background()); tokenErr != nil {
				t.Fatalf("vaultToken: %v", tokenErr)
			}
			want := before.Add(time.Duration(tt.leaseSecs)*time.Second - tt.wantLead)
			if src.tokenRefresh.Before(want) || src.tokenRefresh.After(want.Add(5*time.Second)) {
				t.Errorf("tokenRefresh = %v, want within [%v, %v+5s]", src.tokenRefresh, want, want)
			}
		})
	}
}

func TestVaultTokenRespectsCancelledContext(t *testing.T) {
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	// Hold the lock so the caller has to queue on it.
	if lockErr := src.mu.lock(context.Background()); lockErr != nil {
		t.Fatalf("lock: %v", lockErr)
	}
	defer src.mu.unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := src.vaultToken(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("vaultToken with cancelled ctx = %v, want context.Canceled", err)
	}
}

func TestInvalidateTokenKeepsSupersededToken(t *testing.T) {
	// A concurrent login may have already replaced the token by the time a
	// failed call reports; dropping the new one would force a pointless
	// re-login on every other caller.
	fv := newFakeVault(t)
	src, err := NewSignerSource(fv.config())
	if err != nil {
		t.Fatalf("NewSignerSource: %v", err)
	}
	if _, tokenErr := src.vaultToken(context.Background()); tokenErr != nil {
		t.Fatalf("vaultToken: %v", tokenErr)
	}

	src.invalidateToken("a-token-from-an-earlier-login")
	if src.token == "" {
		t.Error("invalidateToken dropped a token it did not fail on")
	}
	src.invalidateToken(src.token)
	if src.token != "" {
		t.Error("invalidateToken kept the token the call actually failed on")
	}
}

func TestCallVaultAcceptsAny2xx(t *testing.T) {
	// Vault answers some reads with 204; only non-2xx is an error.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"data":{"public_key":"accepted"}}`))
	}))
	t.Cleanup(server.Close)

	src := &SignerSource{httpClient: server.Client(), mu: make(ctxMutex, 1)}
	var out struct {
		Data struct {
			PublicKey string `json:"public_key"`
		} `json:"data"`
	}
	if err := src.callVault(context.Background(), http.MethodGet, server.URL, "", nil, &out); err != nil {
		t.Fatalf("callVault with 202: %v", err)
	}
	if out.Data.PublicKey != "accepted" {
		t.Errorf("decoded public_key = %q, want accepted", out.Data.PublicKey)
	}
}

func TestCallVaultSurfacesDecodeFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{not json"))
	}))
	t.Cleanup(server.Close)

	src := &SignerSource{httpClient: server.Client(), mu: make(ctxMutex, 1)}
	var out struct{}
	err := src.callVault(context.Background(), http.MethodGet, server.URL, "", nil, &out)
	if err == nil || !strings.Contains(err.Error(), "decode response") {
		t.Errorf("callVault error = %v, want a decode failure", err)
	}
}
