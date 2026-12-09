// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/mcpserver"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// mcpSessionHeader is the Streamable HTTP session header MCP clients echo on
// every request after initialize.
const mcpSessionHeader = "Mcp-Session-Id"

type dynamicMuxCacheEntry struct {
	mux    *http.ServeMux
	mcp    http.Handler
	setter func(ctx context.Context, enabled bool, updatedBy string) error
}

// DynamicHTTPMuxBuilder resolves a tenant ID to the HTTP mux for its active config.
type DynamicHTTPMuxBuilder func(ctx context.Context, tenantID string) (*http.ServeMux, error)

// DynamicMaintenanceModeSetterLookup resolves the MaintenanceModeSetter for a tenant.
type DynamicMaintenanceModeSetterLookup func(ctx context.Context, tenantID string) (func(context.Context, bool, string) error, error)

// NewTenantMuxResolver adapts a dynamic mux builder to request-scoped tenant routing.
func NewTenantMuxResolver(builder DynamicHTTPMuxBuilder) router.TenantMuxResolver {
	return func(r *http.Request) (*http.ServeMux, error) {
		tenantID := router.TenantValueFromRequest(r)
		if tenantID == "" {
			return nil, nil
		}
		return builder(r.Context(), tenantID)
	}
}

// NewCachedDynamicHTTPMuxBuilder caches route registration by tenant and active config ref.
// It also returns a DynamicMaintenanceModeSetterLookup for retrieving per-tenant setters.
func NewCachedDynamicHTTPMuxBuilder(logger *slog.Logger, getter DynamicConfigGetter, infra ModuleInfra, opts ...DynamicDefinitionOption) (DynamicHTTPMuxBuilder, DynamicMaintenanceModeSetterLookup) {
	c := newDynamicMuxCache(logger, getter, infra, opts...)
	return c.muxBuilder, c.setterLookup
}

// NewDynamicTenantRouting checks the MCP scope before loading the selected
// tenant's modules. Other routes use the same per-tenant mux cache.
func NewDynamicTenantRouting(logger *slog.Logger, getter DynamicConfigGetter, infra ModuleInfra, opts ...DynamicDefinitionOption) (router.TenantMuxResolver, DynamicMaintenanceModeSetterLookup) {
	c := newDynamicMuxCache(logger, getter, infra, opts...)
	return c.resolver(), c.setterLookup
}

func (c *dynamicMuxCache) resolver() router.TenantMuxResolver {
	tenantMux := NewTenantMuxResolver(c.muxBuilder)

	// A server with no tools and no sessions answers every session ID the way
	// a tenant's MCP handler answers one it does not hold.
	unknownSession := mcpserver.NewMcpServer(nil).Handler()
	// mcpGate carries the MCP routes with the scope the tenant mux gives
	// them; its handler builds the tenant's mux only after authorization.
	mcpGate := http.NewServeMux()
	mcpserver.RegisterHandler(authz.NewAuthorizedMux(router.WithRouteTags(mcpGate), c.infra.Authorizer), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, tenantID := r.Context(), router.TenantValueFromRequest(r)
		version, snapshot, err := c.snapshot(ctx, tenantID)
		if err != nil {
			c.logger.Error("failed to resolve tenant HTTP mux", "method", r.Method, "path", r.URL.Path, "error", err)
			htmlutil.WriteInternalServerError(w, r, "tenant route unavailable")
			return
		}
		if info := tenant.FromContext(ctx).PrimaryTenant(); info == nil || info.ConfigTOML != snapshot.ConfigTOML {
			htmlutil.WriteServiceUnavailable(w, r, "tenant configuration changed; retry the request")
			return
		}
		entry := version.entry.Load()
		if entry == nil {
			if r.Header.Get(mcpSessionHeader) != "" {
				unknownSession.ServeHTTP(w, r)
				return
			}
			if snapshot.IsZero() {
				// An uncached handler's sessions are unreachable after this request.
				htmlutil.WriteServiceUnavailable(w, r, "tenant configuration has no stable identity; MCP is unavailable")
				return
			}
			entry, err = c.build(ctx, tenantID, version, snapshot)
			if err != nil {
				c.logger.Error("failed to resolve tenant HTTP mux", "method", r.Method, "path", r.URL.Path, "error", err)
				htmlutil.WriteInternalServerError(w, r, "tenant route unavailable")
				return
			}
		}
		entry.mcp.ServeHTTP(w, r)
	}))

	return func(r *http.Request) (*http.ServeMux, error) {
		if router.TenantValueFromRequest(r) != "" {
			if _, pattern := mcpGate.Handler(r); pattern != "" {
				return mcpGate, nil
			}
		}
		return tenantMux(r)
	}
}

// dynamicMuxCache builds tenant muxes from their active configs and caches
// them by config ref.
type dynamicMuxCache struct {
	logger  *slog.Logger
	getter  DynamicConfigGetter
	infra   ModuleInfra
	opts    []DynamicDefinitionOption
	skips   *skipReporter
	tenants sync.Map // selected tenant key -> current *muxVersion
}

func newDynamicMuxCache(logger *slog.Logger, getter DynamicConfigGetter, infra ModuleInfra, opts ...DynamicDefinitionOption) *dynamicMuxCache {
	parsedOpts := parseDynamicDefinitionOptions(opts...)
	return &dynamicMuxCache{
		logger: logger,
		getter: getter,
		infra:  infra,
		opts:   opts,
		skips:  parsedOpts.skipReporterOrDefault(logger),
	}
}

// A slow build can publish only to the version it started with.
type muxVersion struct {
	ref   tenant.ConfigRef
	entry atomic.Pointer[dynamicMuxCacheEntry]
}

// Observe the cache before reading the database. If another request replaces
// that version during the read, retry before using or publishing the result.
func (c *dynamicMuxCache) snapshot(ctx context.Context, tenantID string) (*muxVersion, *tenant.ConfigSnapshot, error) {
	key := selectedTenantKey(ctx, tenantID)
	for {
		before, found := c.tenants.Load(key)
		snapshot, err := c.getter.GetDynamicConfigSnapshot(ctx, key)
		if err != nil {
			return nil, nil, err
		}
		if found && !snapshot.IsZero() && before.(*muxVersion).ref == snapshot.ConfigRef {
			if current, _ := c.tenants.Load(key); current == before {
				return before.(*muxVersion), snapshot, nil
			}
			continue
		}

		version := &muxVersion{ref: snapshot.ConfigRef}
		if found {
			if c.tenants.CompareAndSwap(key, before, version) {
				return version, snapshot, nil
			}
		} else if _, loaded := c.tenants.LoadOrStore(key, version); !loaded {
			return version, snapshot, nil
		}
	}
}

func (c *dynamicMuxCache) build(ctx context.Context, tenantID string, version *muxVersion, snapshot *tenant.ConfigSnapshot) (*dynamicMuxCacheEntry, error) {
	if entry := version.entry.Load(); entry != nil {
		return entry, nil
	}
	tenantInfra := c.infra
	tenantInfra.tenantID = tenantID
	result, err := BuildHTTPMuxFromTOML(c.logger, snapshot.ConfigTOML, tenantInfra, c.opts...)
	if err != nil {
		return nil, err
	}
	entry := &dynamicMuxCacheEntry{mux: result.Mux, mcp: result.mcp, setter: result.MaintenanceModeSetter}
	if !version.entry.CompareAndSwap(nil, entry) {
		return version.entry.Load(), nil
	}
	metricTenant := tenantcontext.ResolveMetricTenant(identity.TenantIdentity{TenantID: tenantID})
	c.skips.report(ctx, metricTenant, skipSourceHTTPMux, result.skipped)
	return entry, nil
}

func (c *dynamicMuxCache) entry(ctx context.Context, tenantID string) (*dynamicMuxCacheEntry, error) {
	version, snapshot, err := c.snapshot(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return c.build(ctx, tenantID, version, snapshot)
}

func (c *dynamicMuxCache) muxBuilder(ctx context.Context, tenantID string) (*http.ServeMux, error) {
	entry, err := c.entry(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return entry.mux, nil
}

func (c *dynamicMuxCache) setterLookup(ctx context.Context, tenantID string) (func(context.Context, bool, string) error, error) {
	entry, err := c.entry(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	return entry.setter, nil
}

// selectedTenantKey returns the UUID of the tenant ctx selected when tenantID
// names it, and tenantID otherwise.
func selectedTenantKey(ctx context.Context, tenantID string) string {
	tc := tenant.FromContext(ctx)
	if id := tc.PrimaryTenantUUID(); id != nil && tc.TenantID == tenantID {
		return id.String()
	}
	return tenantID
}
