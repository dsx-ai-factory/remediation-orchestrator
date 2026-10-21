// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package moduleloader

import (
	"context"
	"log/slog"
	"net/http"
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type dynamicHTTPMuxCacheKey struct {
	tenantID string
	ref      tenant.ConfigRef
}

type dynamicMuxCacheEntry struct {
	mux    *http.ServeMux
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

// NewCachedDynamicHTTPMuxBuilder caches route registration by stable config identity.
// It also returns a DynamicMaintenanceModeSetterLookup for retrieving per-tenant setters.
func NewCachedDynamicHTTPMuxBuilder(logger *slog.Logger, getter DynamicConfigGetter, infra ModuleInfra, opts ...DynamicDefinitionOption) (DynamicHTTPMuxBuilder, DynamicMaintenanceModeSetterLookup) {
	var mu sync.Mutex
	cache := map[dynamicHTTPMuxCacheKey]*dynamicMuxCacheEntry{}
	currentByTenant := map[string]dynamicHTTPMuxCacheKey{}
	parsedOpts := parseDynamicDefinitionOptions(opts...)
	skips := parsedOpts.skipReporterOrDefault(logger)

	build := func(ctx context.Context, tenantID string) (*dynamicMuxCacheEntry, error) {
		snapshot, err := getter.GetDynamicConfigSnapshot(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		tenantInfra := infra
		tenantInfra.tenantID = tenantID
		metricTenant := tenantcontext.ResolveMetricTenant(identity.TenantIdentity{TenantID: tenantID})
		if snapshot.IsZero() {
			built, buildErr := BuildHTTPMuxFromTOML(logger, snapshot.ConfigTOML, tenantInfra, opts...)
			if buildErr != nil {
				return nil, buildErr
			}
			skips.report(ctx, metricTenant, skipSourceHTTPMux, built.skipped)
			return &dynamicMuxCacheEntry{mux: built.Mux, setter: built.MaintenanceModeSetter}, nil
		}

		key := dynamicHTTPMuxCacheKey{tenantID: tenantID, ref: snapshot.ConfigRef}
		mu.Lock()
		if entry := cache[key]; entry != nil {
			mu.Unlock()
			return entry, nil
		}
		mu.Unlock()

		result, err := BuildHTTPMuxFromTOML(logger, snapshot.ConfigTOML, tenantInfra, opts...)
		if err != nil {
			return nil, err
		}
		entry := &dynamicMuxCacheEntry{mux: result.Mux, setter: result.MaintenanceModeSetter}

		mu.Lock()
		if existing := cache[key]; existing != nil {
			mu.Unlock()
			return existing, nil
		}
		if previous, ok := currentByTenant[tenantID]; ok && previous != key {
			delete(cache, previous)
		}
		cache[key] = entry
		currentByTenant[tenantID] = key
		mu.Unlock()
		// Only the build that lands in the cache reports, so a config version
		// counts once however many first requests race to build it.
		skips.report(ctx, metricTenant, skipSourceHTTPMux, result.skipped)
		return entry, nil
	}

	muxBuilder := DynamicHTTPMuxBuilder(func(ctx context.Context, tenantID string) (*http.ServeMux, error) {
		entry, err := build(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		return entry.mux, nil
	})

	setterLookup := DynamicMaintenanceModeSetterLookup(func(ctx context.Context, tenantID string) (func(context.Context, bool, string) error, error) {
		entry, err := build(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		return entry.setter, nil
	})

	return muxBuilder, setterLookup
}
