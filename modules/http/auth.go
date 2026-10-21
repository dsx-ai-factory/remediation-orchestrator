// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package http

import (
	"context"
	"errors"
	"fmt"
	stdhttp "net/http"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// authProfileContextKey carries the request's auth profile through the request
// context so checkRedirect can re-authorize each redirect hop against it.
type authProfileContextKey struct{}

// maxRedirects bounds redirect hops. net/http only enforces its own limit when
// CheckRedirect is nil, so setting checkRedirect means we must re-impose one.
const maxRedirects = 10

var errAuthURLNotPermitted = errors.New("auth profile URL not permitted")

// authorizeURL rejects a URL not covered by the profile's AllowedURLPrefixes
// (empty = unrestricted), so its token can't leak to an unexpected host.
func (a *activities) authorizeURL(profileName, rawURL string) error {
	profile, ok := a.auth[profileName]
	if !ok {
		return fmt.Errorf("http: unknown auth profile %q", profileName)
	}
	if len(profile.AllowedURLPrefixes) == 0 {
		return nil
	}
	for _, prefix := range profile.AllowedURLPrefixes {
		// Drop a trailing slash so the boundary check below still admits
		// sub-paths of a prefix like "https://host/api/".
		p := strings.TrimRight(prefix, "/")
		if strings.HasPrefix(rawURL, p) {
			rest := rawURL[len(p):]
			if rest == "" || rest[0] == '/' || rest[0] == '?' || rest[0] == '#' {
				return nil
			}
		}
	}
	return fmt.Errorf("http: auth profile %q: %w", profileName, errAuthURLNotPermitted)
}

// checkRedirect re-authorizes every redirect hop against the profile's allowlist
// so a redirect cannot forward the bearer token to a host outside it (net/http
// forwards Authorization to subdomains, which the initial check alone misses).
func (a *activities) checkRedirect(req *stdhttp.Request, via []*stdhttp.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("http: stopped after %d redirects", maxRedirects)
	}
	profile, ok := req.Context().Value(authProfileContextKey{}).(string)
	if !ok || profile == "" {
		return nil
	}
	return a.authorizeURL(profile, req.URL.String())
}

// applyAuth attaches the profile's bearer token to req: it rejects a URL outside
// the profile's allowlist, threads the profile into the request context so
// checkRedirect can re-authorize each redirect hop, and mints the token. A blank
// profile is a no-op. Every authenticated egress path (do, OpenFile) goes through
// this so none can omit the allowlist or the redirect wiring.
func (a *activities) applyAuth(req *stdhttp.Request, profile string) (*stdhttp.Request, error) {
	if profile == "" {
		return req, nil
	}
	if err := a.authorizeURL(profile, req.URL.String()); err != nil {
		return nil, err
	}
	req = req.WithContext(context.WithValue(req.Context(), authProfileContextKey{}, profile))
	token, err := a.mintToken(profile)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	return req, nil
}

// mintToken returns a bearer token for the profile from its cached TokenSource,
// which mints on first use and refreshes near expiry, inside the activity.
func (a *activities) mintToken(profileName string) (string, error) {
	ts, err := a.tokenSource(profileName)
	if err != nil {
		return "", err
	}
	tok, err := ts.Token()
	if err != nil {
		return "", fmt.Errorf("http: token for profile %q: %w", profileName, err)
	}
	return tok.AccessToken, nil
}

// tokenSource lazily builds and caches one TokenSource per profile, fetching
// tokens through the module client so force_ipv4 / disable_http2 apply.
func (a *activities) tokenSource(profileName string) (oauth2.TokenSource, error) {
	a.tokenMu.Lock()
	defer a.tokenMu.Unlock()

	if ts, ok := a.tokenSources[profileName]; ok {
		return ts, nil
	}

	profile, ok := a.auth[profileName]
	if !ok {
		return nil, fmt.Errorf("http: unknown auth profile %q", profileName)
	}

	cfg := clientcredentials.Config{
		ClientID:     profile.ClientID,
		ClientSecret: profile.ClientSecret,
		TokenURL:     profile.TokenURL,
		AuthStyle:    oauth2.AuthStyleInParams,
	}
	if profile.Scope != "" {
		cfg.Scopes = []string{profile.Scope}
	}

	// Background ctx: the source outlives any single request; the client timeout
	// bounds each fetch.
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, a.client)
	ts := cfg.TokenSource(ctx)

	if a.tokenSources == nil {
		a.tokenSources = make(map[string]oauth2.TokenSource)
	}
	a.tokenSources[profileName] = ts
	return ts, nil
}
