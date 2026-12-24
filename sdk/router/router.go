// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package router

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"

	"github.com/felixge/httpsnoop"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	semconv "go.opentelemetry.io/otel/semconv/v1.27.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/staticurl"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/theme"
)

// tenantExemptPrefixes lists URL path prefixes that don't require tenant context.
// Requests to these paths won't log a warning when no tenant is specified.
var tenantExemptPrefixes = []string{
	"/static/",
	"/metrics",
	"/healthz",
	"/readyz",
}

type ServeMux interface {
	Handle(pattern string, handler http.Handler)
	HandleFunc(pattern string, handlerFunc func(http.ResponseWriter, *http.Request))
}

type responseStartedPanic struct {
	value any
}

// TenantManager is the subset of tenantmanager.TenantManager used by the router.
// Declared at point of use so router does not import tenantmanager, which would
// create a cycle through moduleloader and the module packages.
type TenantManager interface {
	GetDefaultTenant(ctx context.Context) (*tenant.TenantInfo, error)
	GetTenants(ctx context.Context, tenantUUIDs []uuid.UUID) (map[uuid.UUID]*tenant.TenantInfo, error)
	ResolveTenant(ctx context.Context, identifier string) (*tenant.TenantInfo, error)
	Environments() []tenant.Environment
	ListTenantOptions(ctx context.Context) ([]tenant.TenantOption, error)
}

type httpServeMuxWrapper struct {
	*http.ServeMux
}

func WithRouteTags(httpMux *http.ServeMux) httpServeMuxWrapper {
	return httpServeMuxWrapper{httpMux}
}

func (m httpServeMuxWrapper) Handle(pattern string, handler http.Handler) {
	handler = demangleNVProxyPath(handler)
	m.ServeMux.Handle(pattern, withRouteTelemetry(pattern, handler))
}

func (m httpServeMuxWrapper) HandleFunc(pattern string, handlerFunc func(http.ResponseWriter, *http.Request)) {
	m.ServeMux.Handle(pattern, withRouteTelemetry(pattern, http.HandlerFunc(handlerFunc)))
}

// WithRequestContext uses WithContext to attach tenant and other request data,
// copying the request. ServeMux sets Pattern on that copy, so the outer otelhttp
// handler needs the route through the shared metric labeler and span instead.
func withRouteTelemetry(pattern string, next http.Handler) http.Handler {
	// ServeMux patterns can include a method and host; http.route is path-only.
	route := semconv.HTTPRoute(pattern[strings.IndexByte(pattern, '/'):])
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if labeler, ok := otelhttp.LabelerFromContext(r.Context()); ok {
			labeler.Add(route)
		}
		trace.SpanFromContext(r.Context()).SetAttributes(route)
		next.ServeHTTP(w, r)
	})
}

// WithRecoveryHandler keeps the outer recovery boundary independent of request
// initialization, which may itself panic before static assets can be resolved.
func WithRecoveryHandler(logger *slog.Logger, httpMux http.Handler) http.Handler {
	return withRecoveryHandler(logger, httpMux, false)
}

// WithPageRecoveryHandler must run inside WithRequestContext because styled
// errors require its static asset provider and tenant context to render correctly.
func WithPageRecoveryHandler(logger *slog.Logger, httpMux http.Handler) http.Handler {
	return withRecoveryHandler(logger, httpMux, true)
}

func withRecoveryHandler(logger *slog.Logger, httpMux http.Handler, renderPage bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		responseStarted := false
		response := httpsnoop.Wrap(w, httpsnoop.Hooks{
			Hijack: func(next httpsnoop.HijackFunc) httpsnoop.HijackFunc {
				return func() (net.Conn, *bufio.ReadWriter, error) {
					connection, readWriter, err := next()
					if err == nil {
						responseStarted = true
					}
					return connection, readWriter, err
				}
			},
			WriteHeader: func(next httpsnoop.WriteHeaderFunc) httpsnoop.WriteHeaderFunc {
				return func(statusCode int) {
					next(statusCode)
					// Informational headers still allow a final error response, except
					// 101, which commits the connection to a different protocol.
					if statusCode >= http.StatusOK || statusCode == http.StatusSwitchingProtocols {
						responseStarted = true
					}
				}
			},
			Write: func(next httpsnoop.WriteFunc) httpsnoop.WriteFunc {
				return func(body []byte) (int, error) {
					responseStarted = true
					return next(body)
				}
			},
			ReadFrom: func(next httpsnoop.ReadFromFunc) httpsnoop.ReadFromFunc {
				return func(source io.Reader) (int64, error) {
					responseStarted = true
					return next(source)
				}
			},
			Flush: func(next httpsnoop.FlushFunc) httpsnoop.FlushFunc {
				return func() {
					responseStarted = true
					next()
				}
			},
			FlushError: func(next httpsnoop.FlushErrorFunc) httpsnoop.FlushErrorFunc {
				return func() error {
					responseStarted = true
					return next()
				}
			},
			WriteString: func(next httpsnoop.WriteStringFunc) httpsnoop.WriteStringFunc {
				return func(body string) (int, error) {
					responseStarted = true
					return next(body)
				}
			},
		})
		defer func() {
			if recovered := recover(); recovered != nil {
				if propagated, ok := recovered.(responseStartedPanic); ok {
					panic(propagated.value)
				}
				logger.Error("panic in http handler", "error", recovered, "stack", string(debug.Stack()))
				if responseStarted {
					// Tell an outer recovery layer that rendering another response is unsafe.
					panic(responseStartedPanic{value: recovered})
				}
				if renderPage {
					htmlutil.WriteInternalServerError(w, r, "")
				} else {
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}
		}()

		httpMux.ServeHTTP(response, r)
	})
}

type responseRecorder struct {
	w          http.ResponseWriter
	statusCode int
	body       []byte
}

func (r *responseRecorder) Write(b []byte) (int, error) {
	// cap and keep only the most recent write
	maxSize := 1024
	if len(b) > maxSize {
		r.body = b[:maxSize]
	} else {
		r.body = b
	}
	return r.w.Write(b)
}

func (r *responseRecorder) WriteHeader(statusCode int) {
	r.statusCode = statusCode
	r.w.WriteHeader(statusCode)
}

func (r *responseRecorder) Header() http.Header {
	return r.w.Header()
}

// WithErrorLoggingHandler logs requests that returned a 4XX or 5XX status code.
func WithErrorLoggingHandler(logger *slog.Logger, httpMux http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &responseRecorder{w: w}
		httpMux.ServeHTTP(rec, r)
		if rec.statusCode >= 400 {
			logger.Error("request failed", "method", r.Method, "url", r.URL.String(), "status", rec.statusCode, "body", string(rec.body))
		}
	})
}

// TenantHeader is the HTTP header name for tenant selection in htmx requests.
// Contains the tenant UUID for stable identification across renames.
const TenantHeader = "X-Tenant-UUID"

// TenantQueryParam is the URL query parameter name for tenant selection.
// Contains the human-readable tenant ID, e.g. ?tenant=pdx-prod
// Also accepts UUIDs for backwards compatibility with old bookmarks.
const TenantQueryParam = tenant.QueryParam

// WithRequestContext wraps an http.Handler with all request-scoped context injection.
// This combines: static URLs, theme, tenant selection, and tenant enrichment.
// When a staticProvider is given, it is used directly (e.g. manifest-backed). Otherwise a
// hash-based provider is created from the lookup.
// Tenant initialization errors stay plain text because these failures can also
// block the static assets needed to display a styled error page.
func WithRequestContext(
	tenantManager TenantManager,
	lookup staticurl.FileHashLookup,
	next http.Handler,
	staticProvider ...staticurl.Provider,
) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		// 1. Static URL provider (global)
		var provider staticurl.Provider
		if len(staticProvider) > 0 && staticProvider[0] != nil {
			provider = staticProvider[0]
		} else {
			provider = staticurl.NewProvider(lookup)
		}
		ctx = staticurl.NewContext(ctx, provider)

		// 2. Theme from cookie (global)
		colorScheme := theme.ColorSchemeDark // default for SSR
		if cookie, err := r.Cookie("maestroTheme"); err == nil {
			switch theme.ColorScheme(cookie.Value) {
			case theme.ColorSchemeLight:
				colorScheme = theme.ColorSchemeLight
			case theme.ColorSchemeDark:
				colorScheme = theme.ColorSchemeDark
			case theme.ColorSchemeHighContrast:
				colorScheme = theme.ColorSchemeHighContrast
			case theme.ColorSchemeAuto:
				colorScheme = theme.ColorSchemeDark // server can't detect OS preference
			}
		} else if cookie, err := r.Cookie("darkMode"); err == nil {
			// Backward compat: old boolean cookie
			if cookie.Value != "true" {
				colorScheme = theme.ColorSchemeLight
			}
		}
		ctx = theme.NewContext(ctx, &theme.ThemeContext{ColorScheme: colorScheme})
		r = r.WithContext(ctx)

		// 3. Tenant selection (priority: param > header > default; see getTenantIDsFromRequest)
		selectedTenants, tenantErr := getTenantIDsFromRequest(ctx, r, tenantManager)
		if tenantErr != nil {
			slog.Warn("tenant resolution failed", "error", tenantErr, "method", r.Method, "path", r.URL.Path)
			http.Error(w, "tenant not found", http.StatusNotFound)
			return
		}

		// 4. If no tenant specified, fall back to default tenant.
		// Don't set a cookie here — cookies are shared across tabs,
		// so setting one would overwrite another tab's tenant selection.
		// The client-side sessionStorage handles per-tab persistence.
		if len(selectedTenants) == 0 {
			tenantExempt := isTenantExempt(r.URL.Path)
			if !tenantExempt {
				slog.Warn("no tenant in request, using default tenant",
					"method", r.Method,
					"path", r.URL.Path,
				)
			}
			defaultInfo, err := tenantManager.GetDefaultTenant(ctx)
			if err != nil {
				slog.Error("failed to load default tenant", "error", err)
				if !tenantExempt {
					http.Error(w, "tenant not found", http.StatusNotFound)
					return
				}
			}
			if defaultInfo != nil {
				selectedTenants = []uuid.UUID{defaultInfo.Tenant.UUID}
			}
		}

		// 5. Create, inject, and enrich TenantContext
		tc := &tenant.TenantContext{
			Environments: tenantManager.Environments(),
		}
		ctx = tenant.NewContext(ctx, tc)
		r = r.WithContext(ctx)
		if htmlutil.EnableOnboardingUI {
			tenantOptions, err := tenantManager.ListTenantOptions(ctx)
			if err != nil {
				slog.Error("failed to load tenant switcher options", "error", err)
				http.Error(w, "failed to load tenant switcher options", http.StatusInternalServerError)
				return
			}
			tc.TenantOptions = tenantOptions
		}
		if len(selectedTenants) > 0 {
			tc.SelectedTenants = selectedTenants[:1] // Currently single tenant only
		}

		// 6. Load tenant info and parse config
		infos, err := tenantManager.GetTenants(ctx, tc.SelectedTenants)
		if err == nil {
			tc.TenantInfos = infos
		}

		if primary := tc.PrimaryTenant(); primary != nil {
			// Set tenant ID before the config check below, so a tenant whose
			// config fails to parse still has its 500 attributed to it rather
			// than dropping out of the per-tenant error rate entirely.
			if primary.Tenant.ID != nil {
				tc.TenantID = *primary.Tenant.ID
			}

			if primary.ConfigParseError != "" {
				labelTenantOnServerMetrics(ctx, r, tc, "")
				slog.Error("tenant has broken TOML config",
					"tenantUUID", tc.SelectedTenants[0],
					"error", primary.ConfigParseError)
				http.Error(w, fmt.Sprintf("tenant config error: %s", primary.ConfigParseError), http.StatusInternalServerError)
				return
			}

			// Use cached parsed config (parsed once when tenant is loaded)
			if cfg := primary.ParsedConfig; cfg != nil {
				tc.Datacenter = cfg.Datacenter
				tc.CSP = cfg.CSP
				tc.EnvColor = cfg.EnvColor
				tc.TemporalUIBaseURL = cfg.TemporalUIBaseURL
				tc.WorkflowLogsBaseURL = cfg.WorkflowLogsBaseURL
				tc.SlurmRacksConfigured = cfg.HasSlurmRackNamingPattern()
				tc.TopologyAvailable = cfg.IsTopologyAvailable()
			}
		}

		// 7. Attribute the otelhttp server metrics to the tenant this request was
		// served under.
		labelTenantOnServerMetrics(ctx, r, tc, tc.Datacenter)

		// 8. Set OTel baggage for distributed tracing
		if tc.TenantID != "" {
			var members []baggage.Member
			if m, err := baggage.NewMember("tenant_id", tc.TenantID); err == nil {
				members = append(members, m)
			}
			if tc.Datacenter != "" {
				if m, err := baggage.NewMember("tenant_datacenter", tc.Datacenter); err == nil {
					members = append(members, m)
				}
			}
			if tc.CSP != "" {
				if m, err := baggage.NewMember("tenant_csp", tc.CSP); err == nil {
					members = append(members, m)
				}
			}
			if len(members) > 0 {
				if b, err := baggage.New(members...); err == nil {
					ctx = baggage.ContextWithBaggage(ctx, b)
				}
			}
		}

		// 9. Continue with the enriched request context
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// getTenantIDsFromRequest extracts and resolves a tenant identifier from the request.
// Returns (nil, nil) when no tenant is specified.
// Returns a non-nil error when a tenant is specified but can't be resolved.
//
// Priority: ?tenant= query param > X-Tenant-UUID header
//
// The URL param is preferred because it is set by the server-side template and is
// authoritative for the rendered page. The header comes from client-side sessionStorage
// which can be stale (e.g. after navigating away and back without a full page reload).
// When no URL param is present the header is used, which covers API calls from
// maestro.fetch() and other non-page requests.
func getTenantIDsFromRequest(ctx context.Context, r *http.Request, tm TenantManager) ([]uuid.UUID, error) {
	var identifier string
	if q := strings.TrimSpace(r.URL.Query().Get(TenantQueryParam)); q != "" {
		identifier = q
	} else if h := strings.TrimSpace(r.Header.Get(TenantHeader)); h != "" {
		identifier = h
	}
	if identifier == "" {
		return nil, nil
	}
	info, err := tm.ResolveTenant(ctx, identifier)
	if err != nil {
		return nil, fmt.Errorf("unknown tenant %q: %w", identifier, err)
	}
	return []uuid.UUID{info.Tenant.UUID}, nil
}

// TenantRedirectHandler returns an http.Handler that 307-redirects to target
// while preserving the ?tenant= query param from the original request.
func TenantRedirectHandler(target string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t := r.URL.Query().Get(TenantQueryParam)
		if t == "" {
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			return
		}
		parsed, err := url.Parse(target)
		if err != nil {
			slog.Error("failed to parse redirect target", "target", target, "error", err)
			http.Redirect(w, r, target, http.StatusTemporaryRedirect)
			return
		}
		q := parsed.Query()
		q.Set(TenantQueryParam, t)
		parsed.RawQuery = q.Encode()
		http.Redirect(w, r, parsed.String(), http.StatusTemporaryRedirect)
	})
}

// PrefixRedirectHandler permanently redirects a request under oldPrefix to the
// same path under newPrefix, keeping the full query string so existing links
// keep their tenant and filters. The escaped path is used so encoded segments
// such as %2F survive the redirect.
func PrefixRedirectHandler(oldPrefix, newPrefix string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target := newPrefix + strings.TrimPrefix(r.URL.EscapedPath(), oldPrefix)
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusMovedPermanently)
	}
}

// TenantValueFromRequest returns the tenant identifier from the request context, or "" if none.
func TenantValueFromRequest(r *http.Request) string {
	return tenant.IdentifierFromContext(r.Context())
}

// RequestWithTenantQuery returns a cloned request with the context-resolved tenant in its query
// when the request does not already specify one.
func RequestWithTenantQuery(r *http.Request) *http.Request {
	if strings.TrimSpace(r.URL.Query().Get(TenantQueryParam)) != "" {
		return r
	}

	tenantValue := TenantValueFromRequest(r)
	if tenantValue == "" {
		return r
	}

	cloned := r.Clone(r.Context())
	query := cloned.URL.Query()
	query.Set(TenantQueryParam, tenantValue)
	cloned.URL.RawQuery = query.Encode()
	return cloned
}

// TenantQuerySuffix returns "?tenant=<id>" for the tenant in the request context, or "" if none.
// Use this when building tenant-preserving href URLs in handlers. For redirects, prefer
// HXRedirect or TenantRedirectHandler which apply the suffix automatically.
func TenantQuerySuffix(r *http.Request) string {
	if v := TenantValueFromRequest(r); v != "" {
		return "?" + TenantQueryParam + "=" + v
	}
	return ""
}

// HXRedirect sends an HTMX client-side navigation to target by setting the HX-Redirect header.
// It preserves the current tenant selection as a ?tenant= query param, reading the tenant from
// the request context (set by WithRequestContext middleware).
func HXRedirect(w http.ResponseWriter, r *http.Request, target string) {
	tenantVal := TenantValueFromRequest(r)
	if tenantVal == "" {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	parsed, err := url.Parse(target)
	if err != nil {
		slog.Error("failed to parse redirect target", "target", target, "error", err)
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusOK)
		return
	}
	q := parsed.Query()
	q.Set(TenantQueryParam, tenantVal)
	parsed.RawQuery = q.Encode()
	w.Header().Set("HX-Redirect", parsed.String())
	w.WriteHeader(http.StatusOK)
}

// TenantMuxResolver resolves the current request to a tenant-specific HTTP mux.
type TenantMuxResolver func(*http.Request) (*http.ServeMux, error)

// WithPublicRouting serves routes registered on publicMux before falling
// through to next. It must wrap the complete authenticated application
// middleware stack so public endpoints cannot be blocked by authentication or
// tenant resolution. Only routes registered on publicMux bypass next.
func WithPublicRouting(publicMux *http.ServeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := publicMux.Handler(r); pattern != "" {
			publicMux.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WithTenantRouting serves matched requests from staticMux, otherwise asks
// resolveTenantMux for a tenant-specific mux. 404 if neither serves the request.
//
// Must be wrapped *outside* of any middleware that must apply to both paths.
// Anything wrapped inside the static-mux serve path would silently bypass the
// tenant-mux fallthrough, so the API deliberately exposes only one mux to
// prevent that asymmetry. Chain shape: outer middleware → WithRequestContext
// (sets tenant context) → WithTenantRouting → mux.
func WithTenantRouting(staticMux *http.ServeMux, resolveTenantMux TenantMuxResolver) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		staticHandler, staticPattern := staticMux.Handler(r)
		if staticPattern != "" {
			staticMux.ServeHTTP(w, r)
			return
		}
		staticResponse := generatedMuxResponse(r, staticHandler)
		if staticResponse != nil && staticResponse.statusCode != http.StatusMethodNotAllowed {
			staticResponse.replay(w)
			return
		}

		if resolveTenantMux == nil {
			if staticResponse != nil {
				staticResponse.replay(w)
				return
			}
			serveNotFound(w, r)
			return
		}

		tenantMux, err := resolveTenantMux(r)
		if err != nil {
			slog.Error("failed to resolve tenant HTTP mux", "method", r.Method, "path", r.URL.Path, "error", err)
			htmlutil.WriteInternalServerError(w, r, "tenant route unavailable")
			return
		}
		if tenantMux == nil {
			if staticResponse != nil {
				staticResponse.replay(w)
				return
			}
			serveNotFound(w, r)
			return
		}

		if handler, pattern := tenantMux.Handler(r); pattern == "" {
			if tenantResponse := generatedMuxResponse(r, handler); tenantResponse != nil {
				tenantResponse.replay(w)
			} else if staticResponse != nil {
				staticResponse.replay(w)
			} else {
				serveNotFound(w, r)
			}
			return
		}

		tenantMux.ServeHTTP(w, r)
	})
}

// labelTenantOnServerMetrics attributes this request's otelhttp server metrics
// to the tenant it was served under. otelhttp reads its Labeler after the
// handler chain returns, so an attribute added mid-chain still reaches the
// recorded metric even though the tenant is only known once tenant resolution
// has run. Callers must invoke this before any early return that writes a
// response, otherwise those responses drop out of the per-tenant error rate.
//
// Tenant-exempt paths reach the default-tenant fallback without ever naming a
// tenant, so labelling them would misattribute static asset and probe traffic
// to whichever tenant happens to be the default.
func labelTenantOnServerMetrics(ctx context.Context, r *http.Request, tc *tenant.TenantContext, tenantDatacenter string) {
	tenantIdentity := identity.TenantIdentity{TenantID: tc.TenantID}
	if tenantUUID := tc.PrimaryTenantUUID(); tenantUUID != nil {
		tenantIdentity.TenantUUID = tenantUUID.String()
	}
	metricTenant := tenantcontext.ResolveMetricTenant(tenantIdentity)
	if isTenantExempt(r.URL.Path) {
		return
	}
	if labeler, ok := otelhttp.LabelerFromContext(ctx); ok {
		attrs := []attribute.KeyValue{attribute.String("tenant", metricTenant)}
		if tenantDatacenter != "" {
			attrs = append(attrs, attribute.String("datacenter_name", tenantDatacenter))
		}
		labeler.Add(attrs...)
	}
}

func isTenantExempt(path string) bool {
	for _, prefix := range tenantExemptPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}
