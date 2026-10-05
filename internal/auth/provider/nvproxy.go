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
	"net/http"

	"github.com/golang-jwt/jwt/v4"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
)

// nameNVProxy identifies the NVProxy provider on the profile page.
const nameNVProxy = "NVProxy"

// NVProxy extracts identity from tokens forwarded by the NVProxy reverse
// proxy. NVProxy handles verification; we do an unverified parse to read
// claims only.
type NVProxy struct{}

func (NVProxy) Authenticate(r *http.Request) (*token.Authentication, bool) {
	// API clients pass the proxy token in this header.
	if t := r.Header.Get("X-Nvproxy-Auth-Token"); t != "" {
		if c := claimsFromUnverifiedJWT(t); c != nil {
			return nvproxyAuthentication(c, t), true
		}
	}

	// Cookie set by NVProxy for web UI sessions
	if cookie, err := r.Cookie("nvproxyIdToken"); err == nil && cookie.Value != "" {
		if c := claimsFromUnverifiedJWT(cookie.Value); c != nil {
			return nvproxyAuthentication(c, cookie.Value), true
		}
	}

	return nil, false
}

func nvproxyAuthentication(claims *token.Claims, rawToken string) *token.Authentication {
	return &token.Authentication{
		Claims:     claims,
		Mechanism:  nameNVProxy,
		RawToken:   rawToken,
		AuthHeader: "X-Nvproxy-Auth-Token: " + rawToken,
	}
}

func claimsFromUnverifiedJWT(raw string) *token.Claims {
	mapClaims := parseUnverifiedJWT(raw)
	if mapClaims == nil {
		return nil
	}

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
