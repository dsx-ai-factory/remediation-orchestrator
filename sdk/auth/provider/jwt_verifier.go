// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/golang-jwt/jwt/v4"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

const (
	jwksHTTPTimeout  = 5 * time.Second
	maxJWKSRedirects = 10
)

// trustedIssuers maps each trusted issuer to its verifier. Tokens are routed by
// their unverified iss claim because go-oidc fetches the key set before it
// checks the issuer, so trying every issuer would fetch each other issuer's
// keys on every request.
type trustedIssuers map[string]*oidc.IDTokenVerifier

// newTrustedIssuers parses a JSON array of {issuer, audience, jwksUrl} objects.
func newTrustedIssuers(raw string) (trustedIssuers, error) {
	var entries []struct {
		Issuer   string `json:"issuer"`
		Audience string `json:"audience"`
		JWKSURL  string `json:"jwksUrl"`
	}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &entries); err != nil {
			return nil, fmt.Errorf("parse trusted JWT issuers: %w", err)
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("trusted JWT issuers are required")
	}

	issuers := make(trustedIssuers, len(entries))
	for i, entry := range entries {
		if entry.Issuer == "" || entry.Audience == "" || entry.JWKSURL == "" {
			return nil, fmt.Errorf("trusted JWT issuer %d: issuer, audience and jwksUrl are required", i)
		}
		if _, ok := issuers[entry.Issuer]; ok {
			return nil, fmt.Errorf("trusted JWT issuer %d: issuer %q is already listed", i, entry.Issuer)
		}
		verifier, err := newJWTVerifier(entry.Issuer, entry.Audience, entry.JWKSURL, nil)
		if err != nil {
			return nil, fmt.Errorf("trusted JWT issuer %d: %w", i, err)
		}
		issuers[entry.Issuer] = verifier
	}
	return issuers, nil
}

// verify returns the identity in the token once its issuer's verifier accepts it.
func (issuers trustedIssuers) verify(ctx context.Context, raw string) (*token.Claims, error) {
	issuer := issuerFromUnverifiedJWT(raw)
	verifier, ok := issuers[issuer]
	if !ok {
		return nil, fmt.Errorf("token issuer %q is not trusted", issuer)
	}
	idToken, err := verifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("issuer %q did not verify the token: %w", issuer, err)
	}
	var mapClaims map[string]any
	if err := idToken.Claims(&mapClaims); err != nil {
		return nil, err
	}
	claims := claimsFromJWT(mapClaims)
	if claims == nil {
		return nil, errors.New("token has no email, azp or appid claim")
	}
	return claims, nil
}

// newJWTVerifier accepts tokens that the issuer signed for the audience with a
// key published at jwksURL.
func newJWTVerifier(issuer, audience, jwksURL string, httpClient *http.Client) (*oidc.IDTokenVerifier, error) {
	parsedURL, err := url.Parse(jwksURL)
	if err != nil {
		return nil, fmt.Errorf("invalid JWKS URL %q", jwksURL)
	}
	if err := validateJWKSURL(parsedURL); err != nil {
		return nil, err
	}
	keySet := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), jwksHTTPClient(httpClient)), jwksURL)
	return oidc.NewVerifier(issuer, keySet, &oidc.Config{
		ClientID:             audience,
		SupportedSigningAlgs: []string{oidc.RS256, oidc.ES256},
	}), nil
}

func jwksHTTPClient(base *http.Client) *http.Client {
	client := http.Client{Timeout: jwksHTTPTimeout}
	if base != nil {
		client = *base
		if client.Timeout <= 0 {
			client.Timeout = jwksHTTPTimeout
		}
	}
	baseCheckRedirect := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := validateJWKSURL(req.URL); err != nil {
			return err
		}
		if baseCheckRedirect != nil {
			return baseCheckRedirect(req, via)
		}
		if len(via) >= maxJWKSRedirects {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &client
}

// validateJWKSURL allows plain HTTP only to hosts whose traffic stays inside
// the node or the cluster network.
func validateJWKSURL(parsedURL *url.URL) error {
	if parsedURL.Host == "" {
		return errors.New("JWKS URL must include a host")
	}
	if parsedURL.Scheme == "https" {
		return nil
	}
	if parsedURL.Scheme == "http" && (isLoopbackHost(parsedURL.Hostname()) || isClusterServiceHost(parsedURL.Hostname())) {
		return nil
	}
	return errors.New("JWKS URL must use HTTPS unless the host is loopback or an in-cluster service")
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func isClusterServiceHost(host string) bool {
	return strings.HasSuffix(host, ".svc") || strings.HasSuffix(host, ".svc.cluster.local")
}

func claimsFromJWT(mapClaims map[string]any) *token.Claims {
	authorizedParty, _ := mapClaims["azp"].(string)
	applicationID, _ := mapClaims["appid"].(string)
	email, _ := mapClaims["email"].(string)
	if email == "" {
		if authorizedParty != "" {
			email = "azp:" + authorizedParty
		} else if applicationID != "" {
			email = "appid:" + applicationID
		}
	}
	if email == "" {
		return nil
	}

	name, _ := mapClaims["name"].(string)

	return &token.Claims{
		Email:           email,
		Name:            name,
		Groups:          stringSliceFromClaim(mapClaims["groups"]),
		Roles:           stringSliceFromClaim(mapClaims["roles"]),
		AuthorizedParty: authorizedParty,
		ApplicationID:   applicationID,
	}
}

func issuerFromUnverifiedJWT(raw string) string {
	issuer, _ := parseUnverifiedJWT(raw)["iss"].(string)
	return issuer
}

func parseUnverifiedJWT(raw string) jwt.MapClaims {
	parser := &jwt.Parser{}
	t, _, err := parser.ParseUnverified(raw, jwt.MapClaims{})
	if err != nil {
		return nil
	}

	mapClaims, ok := t.Claims.(jwt.MapClaims)
	if !ok {
		return nil
	}
	return mapClaims
}

func stringSliceFromClaim(raw any) []string {
	switch values := raw.(type) {
	case []any:
		out := make([]string, 0, len(values))
		for _, v := range values {
			s, ok := v.(string)
			if !ok || s == "" {
				continue
			}
			out = append(out, s)
		}
		return out
	case []string:
		out := make([]string, 0, len(values))
		for _, s := range values {
			if s == "" {
				continue
			}
			out = append(out, s)
		}
		return out
	default:
		return nil
	}
}
