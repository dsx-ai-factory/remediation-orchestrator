// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package authz

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// auditRequest writes one structured line per scope-authorization decision so
// operators can answer "who read what, in which tenant" during an incident.
// The line carries identity, tenant, scope, outcome and the calling program,
// never token contents.
//
// Denials log at Warn. Allows log at Info when authorization is enforced; on
// allow-all deployments they drop to Debug, because every request is an allow
// there and the lines carry no decision signal at production verbosity.
//
// Split out from require so tests can drive it with a captured logger;
// require passes slog.Default(), matching how the router middleware logs at
// this layer (threading a logger through Require would change the signature
// for its external callers).
func auditRequest(logger *slog.Logger, r *http.Request, scope string, enforced bool, authzErr error) {
	ctx := r.Context()

	level := slog.LevelInfo
	switch {
	case authzErr != nil:
		level = slog.LevelWarn
	case !enforced:
		level = slog.LevelDebug
	}
	// Skip building the attribute set when the level is off: this sits on the
	// hot path of every request.
	if !logger.Enabled(ctx, level) {
		return
	}

	attrs := []any{
		"caller", auditCaller(ctx),
		"subject", auditSubject(ctx),
		"mechanism", auditMechanism(ctx),
		"tenant_id", auditTenantID(ctx),
		"tenant_uuid", auditTenantUUID(ctx),
		"scope", scope,
		"method", r.Method,
		"path", r.URL.Path,
		"remote_addr", r.RemoteAddr,
		"user_agent", auditUserAgent(r.UserAgent()),
		"client", auditClient(r.UserAgent()),
	}

	if authzErr != nil {
		reason := auditReason(authzErr)
		attrs = append(attrs, "outcome", "deny", "reason", reason)
		// The typed authz errors are fully described by their reason. Anything
		// else is an authz backend failure, and this line is the only trace
		// the request leaves, so carry the error itself.
		if reason == "error" {
			attrs = append(attrs, "error", auditErrorText(authzErr))
		}
	} else {
		attrs = append(attrs, "outcome", "allow")
	}

	logger.Log(ctx, level, "authz decision", attrs...)
}

// auditCaller identifies the caller for the audit line. Bots arriving with
// service tokens surface as "azp:<app-id>" through the email claim.
func auditCaller(ctx context.Context) string {
	claims := token.ClaimsFromContext(ctx)
	if claims == nil {
		return "anonymous"
	}
	if claims.Email != "" {
		return claims.Email
	}
	if claims.Subject != "" {
		return claims.Subject
	}
	return "anonymous"
}

// auditSubject carries the OIDC sub alongside the caller: email reads well
// for a human but is mutable, while sub is the stable provider-scoped
// principal, so correlation across an email change needs both.
func auditSubject(ctx context.Context) string {
	if claims := token.ClaimsFromContext(ctx); claims != nil {
		return claims.Subject
	}
	return ""
}

func auditMechanism(ctx context.Context) string {
	if auth := token.AuthenticationFromContext(ctx); auth != nil {
		return auth.Mechanism
	}
	return ""
}

func auditTenantID(ctx context.Context) string {
	if tc := tenant.FromContext(ctx); tc != nil {
		return tc.TenantID
	}
	return ""
}

func auditTenantUUID(ctx context.Context) string {
	tc := tenant.FromContext(ctx)
	if tc == nil {
		return ""
	}
	if u := tc.PrimaryTenantUUID(); u != nil {
		return u.String()
	}
	return ""
}

// maxAuditErrorLen caps the error text on an audit line. The line must stay
// well under log pipeline per-line limits so its other fields (caller, tenant,
// outcome) always survive intact, and a future authorizer could wrap an
// arbitrarily long error chain.
const maxAuditErrorLen = 1024

func auditErrorText(authzErr error) string {
	msg := authzErr.Error()
	if len(msg) > maxAuditErrorLen {
		return msg[:maxAuditErrorLen] + " (truncated)"
	}
	return msg
}

// Capped for the same reason as maxAuditErrorLen.
const maxAuditUserAgentLen = 256

func auditUserAgent(ua string) string {
	if len(ua) > maxAuditUserAgentLen {
		return ua[:maxAuditUserAgentLen] + " (truncated)"
	}
	return ua
}

func auditClient(ua string) string {
	switch {
	case ua == "":
		return "none"
	case strings.HasPrefix(ua, "mcp-maestro/"):
		return "mcp-maestro"
	case strings.HasPrefix(ua, "maestroctl/"):
		return "maestroctl"
	case strings.Contains(ua, "Mozilla/"):
		return "browser"
	case strings.HasPrefix(ua, "curl/"):
		return "curl"
	case strings.HasPrefix(ua, "node"), strings.HasPrefix(ua, "undici"):
		return "node"
	case strings.HasPrefix(ua, "python-requests/"), strings.HasPrefix(ua, "python-httpx/"),
		strings.HasPrefix(ua, "Python/"), strings.HasPrefix(ua, "aiohttp/"):
		return "python"
	case strings.HasPrefix(ua, "Go-http-client/"):
		return "go"
	default:
		return "other"
	}
}

func auditReason(authzErr error) string {
	var unauthorizedErr *UnauthorizedError
	if errors.As(authzErr, &unauthorizedErr) {
		return "unauthorized"
	}
	var forbiddenErr *ForbiddenError
	if errors.As(authzErr, &forbiddenErr) {
		return "forbidden"
	}
	return "error"
}
