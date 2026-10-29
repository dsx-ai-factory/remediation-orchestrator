// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"log/slog"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// nameNVProxy identifies the NVProxy provider on the profile page.
const nameNVProxy = "NVProxy"

// nvProxy reads identity from tokens forwarded by a trusted ingress proxy,
// after verifying them against the trusted issuers.
type nvProxy struct {
	issuers trustedIssuers
	logger  *slog.Logger
}

func (p nvProxy) Authenticate(r *http.Request) (*token.Authentication, bool) {
	// API clients pass the proxy token in this header.
	if t := r.Header.Get("X-Nvproxy-Auth-Token"); t != "" {
		if c := p.verify(r, "header", t); c != nil {
			return nvproxyAuthentication(c, t), true
		}
	}

	// Cookie set by NVProxy for web UI sessions
	if cookie, err := r.Cookie("nvproxyIdToken"); err == nil && cookie.Value != "" {
		if c := p.verify(r, "cookie", cookie.Value); c != nil {
			return nvproxyAuthentication(c, cookie.Value), true
		}
	}

	return nil, false
}

func (p nvProxy) verify(r *http.Request, location, raw string) *token.Claims {
	claims, err := p.issuers.verify(r.Context(), raw)
	if err != nil {
		p.logger.Warn("nvproxy jwt validation failed",
			slog.String("location", location),
			slog.String("error", err.Error()),
			slog.String("path", r.URL.Path),
			slog.String("remote", r.RemoteAddr))
		return nil
	}
	return claims
}

func nvproxyAuthentication(claims *token.Claims, rawToken string) *token.Authentication {
	return &token.Authentication{
		Claims:     claims,
		Mechanism:  nameNVProxy,
		RawToken:   rawToken,
		AuthHeader: "X-Nvproxy-Auth-Token: " + rawToken,
	}
}
