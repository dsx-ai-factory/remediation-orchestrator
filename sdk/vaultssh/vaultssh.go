// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package vaultssh mints short-lived OpenSSH user certificates from a Vault
// SSH secrets engine, authenticating to Vault with the pod's Kubernetes
// service-account token.
//
// A SignerSource generates a fresh in-memory key pair on every Sign call and
// has Vault sign its public half. The private key never touches disk and is
// never returned to callers in serializable form, so it cannot end up in
// Temporal history; certificate expiry is the only cleanup.
package vaultssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// refreshLead is how long before expiry a cached Vault token is re-minted. It
// collapses to half the lifetime for shorter-lived tokens, which would
// otherwise be stale the moment they are minted.
const refreshLead = 30 * time.Second

const defaultRequestTimeout = 30 * time.Second

const defaultServiceAccountTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// maxErrorResponseBodyBytes bounds Vault response text included in errors: a
// misrouted address answers with a whole HTML page.
const maxErrorResponseBodyBytes = 512

// Config describes one Vault SSH signing role reached via Kubernetes auth.
type Config struct {
	// Addr is the Vault base URL.
	Addr string `toml:"addr" json:"addr,omitempty"`

	// Namespace is the Vault enterprise namespace, sent as X-Vault-Namespace
	// on every call. Empty omits the header.
	Namespace string `toml:"namespace" json:"namespace,omitempty"`

	// AuthMountPath is the Kubernetes/JWT auth mount used to log in, e.g.
	// "jwt/k8s/my-cluster". Per-cluster, so it has no default.
	AuthMountPath string `toml:"auth_mount_path" json:"auth_mount_path,omitempty"`

	// AuthRole is the Vault role name presented at login.
	AuthRole string `toml:"auth_role" json:"auth_role,omitempty"`

	// ServiceAccountTokenPath is the projected service-account token file. It
	// is re-read on every login, so kubelet rotation is picked up without a
	// restart.
	ServiceAccountTokenPath string `toml:"service_account_token_path" json:"service_account_token_path,omitempty"`

	// Mount is the SSH secrets-engine mount holding the CA.
	Mount string `toml:"mount" json:"mount,omitempty"`

	// SSHRole is the signing role under Mount.
	SSHRole string `toml:"ssh_role" json:"ssh_role,omitempty"`

	// RequestTimeout bounds each Vault HTTP call. Defaults to 30s.
	RequestTimeout time.Duration `toml:"request_timeout" json:"request_timeout,omitempty"`
}

// Validate reports whether the config can mint certificates.
func (c Config) Validate() error {
	if c.Addr == "" {
		return errors.New("addr is required")
	}
	u, err := url.Parse(c.Addr)
	if err != nil {
		return fmt.Errorf("addr is not a valid URL: %w", err)
	}
	if err := checkCredentialTransport(u); err != nil {
		return fmt.Errorf("addr %q: %w", c.Addr, err)
	}
	if c.AuthMountPath == "" {
		return errors.New("auth_mount_path is required")
	}
	if c.AuthRole == "" {
		return errors.New("auth_role is required")
	}
	if c.Mount == "" {
		return errors.New("mount is required")
	}
	if c.SSHRole == "" {
		return errors.New("ssh_role is required")
	}
	return nil
}

// checkCredentialTransport reports whether u may carry a Vault credential.
// Every request this package makes sends one (the pod's service-account token
// at login, the Vault token after), so plaintext is only tolerable when it
// never leaves the machine. Applied to the configured address at boot and to
// every redirect target before the client follows it.
func checkCredentialTransport(u *url.URL) error {
	// url.Parse accepts a scheme with no authority, e.g. "https:///vault", so
	// the host is checked separately; otherwise a bad address only fails on
	// the first connection instead of at boot.
	host := u.Hostname()
	if host == "" {
		return errors.New("has no host")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		ip := net.ParseIP(host)
		if host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return errors.New("must use https; http is allowed only for loopback addresses")
	default:
		return fmt.Errorf("must be an https URL, got scheme %q", u.Scheme)
	}
}

// ResponseError is a non-2xx Vault response. It carries the HTTP status so
// callers can separate failures no retry can fix (4xx) from transient ones.
type ResponseError struct {
	StatusCode int
	URL        string
	Body       string
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("vault returned HTTP %d from %s: %s", e.StatusCode, e.URL, e.Body)
}

// SignerSource logs into Vault with the pod identity and signs ephemeral SSH
// key pairs. Safe for concurrent use; only the Vault token is cached, never
// key material.
type SignerSource struct {
	cfg        Config
	httpClient *http.Client

	// mu guards token and tokenRefresh. It is held across the login POST, so
	// it is a context-aware channel mutex rather than a sync.Mutex: a caller
	// whose context ends while queued behind a slow login gets its context
	// error instead of blocking until the login resolves.
	mu           ctxMutex
	token        string
	tokenRefresh time.Time
}

// NewSignerSource validates cfg and returns a SignerSource. No network call
// is made until the first Sign.
func NewSignerSource(cfg Config) (*SignerSource, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.ServiceAccountTokenPath == "" {
		cfg.ServiceAccountTokenPath = defaultServiceAccountTokenPath
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	return &SignerSource{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: timeout,
			// Every request here carries a credential: the login body holds the
			// pod's service-account token and later calls set X-Vault-Token. Go
			// replays a 307/308 body and forwards custom headers across origins,
			// so following a redirect would disclose one of them to whatever
			// host the response names. No destination can be vetted well enough
			// to be worth that, so refuse outright.
			//
			// The cost is that a Vault cluster with request forwarding disabled
			// fails here, because its standby nodes answer with a 307 to the
			// active node. Point addr at an endpoint that reaches the active
			// node directly, as a load-balanced Vault address does.
			CheckRedirect: func(req *http.Request, _ []*http.Request) error {
				return fmt.Errorf("vaultssh: refusing redirect to %s", req.URL.Redacted())
			},
		},
		mu: make(ctxMutex, 1),
	}, nil
}

// IssueCertificateSigner generates a fresh in-memory ed25519 key pair, has Vault sign the
// public half for the given principal, and returns a signer that presents the
// certificate. Callers hold the signer only for the duration of one
// connection; a new call per dial keeps every certificate fresh without any
// renewal bookkeeping.
func (s *SignerSource) IssueCertificateSigner(ctx context.Context, principal string) (ssh.Signer, error) {
	if principal == "" {
		return nil, errors.New("vaultssh: principal is required")
	}
	// The principal goes into Vault's comma-separated valid_principals, so a
	// comma would silently request a certificate for a second principal;
	// whitespace is never a valid principal either. Checked here at the sink so
	// no caller (config default, activity input) can bypass it.
	if strings.ContainsAny(principal, ", \t\n\r\f\v") {
		return nil, fmt.Errorf("vaultssh: principal %q must not contain commas or whitespace", principal)
	}

	token, err := s.vaultToken(ctx)
	if err != nil {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("vaultssh: generate key pair: %w", err)
	}
	keySigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("vaultssh: build signer: %w", err)
	}

	signReq := map[string]string{
		"public_key":       string(ssh.MarshalAuthorizedKey(keySigner.PublicKey())),
		"valid_principals": principal,
	}
	var signResp struct {
		Data struct {
			SignedKey string `json:"signed_key"`
		} `json:"data"`
	}
	signURL := fmt.Sprintf("%s/v1/%s/sign/%s", strings.TrimRight(s.cfg.Addr, "/"), s.cfg.Mount, s.cfg.SSHRole)
	if err = s.callVault(ctx, http.MethodPost, signURL, token, signReq, &signResp); err != nil {
		// A revoked token would otherwise 403 every Sign until tokenRefresh,
		// which can be days away; dropping it makes the next call log in again.
		var respErr *ResponseError
		if errors.As(err, &respErr) && (respErr.StatusCode == http.StatusUnauthorized || respErr.StatusCode == http.StatusForbidden) {
			s.invalidateToken(token)
		}
		return nil, fmt.Errorf("vaultssh: sign public key: %w", err)
	}
	if signResp.Data.SignedKey == "" {
		return nil, errors.New("vaultssh: vault returned an empty signed_key")
	}

	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(signResp.Data.SignedKey))
	if err != nil {
		return nil, fmt.Errorf("vaultssh: parse signed_key: %w", err)
	}
	cert, ok := pub.(*ssh.Certificate)
	if !ok {
		return nil, fmt.Errorf("vaultssh: signed_key is not an SSH certificate (got %T); check that ssh_role %q is a CA signing role", pub, s.cfg.SSHRole)
	}
	certSigner, err := ssh.NewCertSigner(cert, keySigner)
	if err != nil {
		return nil, fmt.Errorf("vaultssh: build certificate signer: %w", err)
	}
	return certSigner, nil
}

// CAPublicKey returns the given SSH mount's CA public key in OpenSSH
// authorized-keys form ("<type> <base64>"). The mount is a parameter because
// user and host certificates chain to different CAs, each held by its own
// mount. It reads the authenticated config/ca endpoint rather than the
// unauthenticated raw public_key one so the response is JSON like every other
// call here and broken auth plumbing surfaces on this cheap read rather than
// at the first Sign.
func (s *SignerSource) CAPublicKey(ctx context.Context, mount string) (string, error) {
	if mount == "" {
		return "", errors.New("vaultssh: mount is required")
	}
	token, err := s.vaultToken(ctx)
	if err != nil {
		return "", err
	}

	var caResp struct {
		Data struct {
			PublicKey string `json:"public_key"`
		} `json:"data"`
	}
	caURL := fmt.Sprintf("%s/v1/%s/config/ca", strings.TrimRight(s.cfg.Addr, "/"), mount)
	if err := s.callVault(ctx, http.MethodGet, caURL, token, nil, &caResp); err != nil {
		var respErr *ResponseError
		if errors.As(err, &respErr) && (respErr.StatusCode == http.StatusUnauthorized || respErr.StatusCode == http.StatusForbidden) {
			s.invalidateToken(token)
		}
		return "", fmt.Errorf("vaultssh: read CA public key: %w", err)
	}
	key := strings.TrimSpace(caResp.Data.PublicKey)
	if key == "" {
		return "", errors.New("vaultssh: vault returned an empty public_key")
	}
	// A malformed CA key should fail here rather than at the consumer.
	if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(key)); err != nil {
		return "", fmt.Errorf("vaultssh: parse public_key: %w", err)
	}
	return key, nil
}

// vaultToken returns a cached Vault client token, logging in again when the
// cache is empty or within refreshLead of expiry. The service-account token
// is re-read per login because kubelet rotates the projected file.
//
// Response shapes here and in Sign follow the Vault HTTP API
// (developer.hashicorp.com/vault/api-docs): login returns auth.client_token
// with lease_duration in seconds; sign returns data.signed_key.
func (s *SignerSource) vaultToken(ctx context.Context) (string, error) {
	if err := s.mu.lock(ctx); err != nil {
		return "", err
	}
	defer s.mu.unlock()

	if s.token != "" && time.Now().Before(s.tokenRefresh) {
		return s.token, nil
	}

	jwt, err := os.ReadFile(s.cfg.ServiceAccountTokenPath)
	if err != nil {
		return "", fmt.Errorf("vaultssh: read service account token at %s: %w", s.cfg.ServiceAccountTokenPath, err)
	}
	trimmed := strings.TrimSpace(string(jwt))
	if trimmed == "" {
		return "", fmt.Errorf("vaultssh: service account token file %s is empty", s.cfg.ServiceAccountTokenPath)
	}

	loginReq := map[string]string{
		"role": s.cfg.AuthRole,
		"jwt":  trimmed,
	}
	var loginResp struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	loginURL := fmt.Sprintf("%s/v1/auth/%s/login", strings.TrimRight(s.cfg.Addr, "/"), strings.Trim(s.cfg.AuthMountPath, "/"))
	if err := s.callVault(ctx, http.MethodPost, loginURL, "", loginReq, &loginResp); err != nil {
		return "", fmt.Errorf("vaultssh: kubernetes login: %w", err)
	}
	if loginResp.Auth.ClientToken == "" {
		return "", errors.New("vaultssh: vault login returned an empty client_token")
	}
	// A non-positive lease would pin a stale token in the cache forever.
	if loginResp.Auth.LeaseDuration <= 0 {
		return "", fmt.Errorf("vaultssh: vault login returned lease_duration %d", loginResp.Auth.LeaseDuration)
	}

	ttl := time.Duration(loginResp.Auth.LeaseDuration) * time.Second
	s.token = loginResp.Auth.ClientToken
	s.tokenRefresh = time.Now().Add(ttl - min(refreshLead, ttl/2))
	return s.token, nil
}

// invalidateToken drops the cached token if it is still the one the failed
// call used, so one revocation triggers exactly one re-login and a token
// already replaced by a concurrent login is left alone.
func (s *SignerSource) invalidateToken(token string) {
	// Lock acquisition cannot use the caller's context: it may already be
	// cancelled, and skipping invalidation would pin the dead token.
	_ = s.mu.lock(context.Background())
	defer s.mu.unlock()
	if s.token == token {
		s.token = ""
		s.tokenRefresh = time.Time{}
	}
}

// callVault is a minimal hand-rolled Vault call rather than the official SDK:
// this package makes a handful of stable requests, and the SDK would add a
// large dependency to a path that handles key material. A nil body sends a
// bare request with no Content-Type, as GET calls require.
func (s *SignerSource) callVault(ctx context.Context, method, url, token string, body, out any) error {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.cfg.Namespace != "" {
		req.Header.Set("X-Vault-Namespace", s.cfg.Namespace)
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorResponseBodyBytes))
		return &ResponseError{StatusCode: resp.StatusCode, URL: url, Body: strings.TrimSpace(string(snippet))}
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response from %s: %w", url, err)
	}
	// Drain trailing bytes so the keep-alive connection can be reused.
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// ctxMutex is a mutex whose acquisition respects context cancellation.
// Sending acquires; receiving releases.
type ctxMutex chan struct{}

func (m ctxMutex) lock(ctx context.Context) error {
	select {
	case m <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m ctxMutex) unlock() { <-m }
