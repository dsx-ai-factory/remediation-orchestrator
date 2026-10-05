// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cspdiscovereddomainsstore

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

type providerTenantKey struct {
	tenantUUID uuid.UUID
	provider   Provider
}

// MockCSPDiscoveredDomainsStore is an in-memory CSPDiscoveredDomainsStore implementation for testing.
type MockCSPDiscoveredDomainsStore struct {
	mu                           sync.RWMutex
	cspDiscoveredDomains         map[providerTenantKey][]*CSPDiscoveredDomain
	cspDiscoveredDomainSnapshots []*CSPDiscoveredDomainSnapshot
}

// NewMockCSPDiscoveredDomainsStore returns a ready-to-use MockCSPDiscoveredDomainsStore.
func NewMockCSPDiscoveredDomainsStore() *MockCSPDiscoveredDomainsStore {
	return &MockCSPDiscoveredDomainsStore{
		cspDiscoveredDomains: make(map[providerTenantKey][]*CSPDiscoveredDomain),
	}
}

func (m *MockCSPDiscoveredDomainsStore) InsertCSPDiscoveredDomainSnapshot(ctx context.Context, snapshot *CSPDiscoveredDomainSnapshot) error {
	if err := validateCSPDiscoveredDomainSnapshot(snapshot); err != nil {
		return err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *snapshot
	cp.TenantUUID = tenantUUID
	cp.SnapshotTime = time.Now()
	m.cspDiscoveredDomainSnapshots = append(m.cspDiscoveredDomainSnapshots, &cp)
	return nil
}

func (m *MockCSPDiscoveredDomainsStore) UpsertCSPDiscoveredDomains(ctx context.Context, provider Provider, domains []*CSPDiscoveredDomain) error {
	if !provider.isValidProvider() {
		return fmt.Errorf("invalid provider %q", provider)
	}
	if err := validateCSPDiscoveredDomains(provider, domains); err != nil {
		return err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	key := providerTenantKey{tenantUUID: tenantUUID, provider: provider}
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()

	incoming := make(map[string]*CSPDiscoveredDomain, len(domains))
	for _, d := range domains {
		incoming[d.ResourceID] = d
	}

	// Update or tombstone existing rows in-place.
	inStore := make(map[string]bool, len(m.cspDiscoveredDomains[key]))
	for _, d := range m.cspDiscoveredDomains[key] {
		inStore[d.ResourceID] = true
		if in, ok := incoming[d.ResourceID]; ok {
			d.HostCount = in.HostCount
			d.InUseCount = in.InUseCount
			d.HealthStatus = in.HealthStatus
			d.Metadata = make(map[string]any, len(in.Metadata))
			maps.Copy(d.Metadata, in.Metadata)
			d.LastSeenAt = now
			d.DisappearedAt = nil
		} else if d.DisappearedAt == nil {
			t := now
			d.DisappearedAt = &t
		}
	}

	// Insert domains not previously seen.
	for _, d := range domains {
		if inStore[d.ResourceID] {
			continue
		}
		cp := *d
		cp.TenantUUID = tenantUUID
		cp.Metadata = make(map[string]any, len(d.Metadata))
		maps.Copy(cp.Metadata, d.Metadata)
		cp.FirstSeenAt = now
		cp.LastSeenAt = now
		cp.DisappearedAt = nil
		m.cspDiscoveredDomains[key] = append(m.cspDiscoveredDomains[key], &cp)
	}
	return nil
}

func (m *MockCSPDiscoveredDomainsStore) GetActiveCSPDiscoveredDomains(ctx context.Context, provider Provider, filter ActiveDomainFilter) ([]*CSPDiscoveredDomain, error) {
	if !provider.isValidProvider() {
		return nil, fmt.Errorf("invalid provider %q", provider)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	key := providerTenantKey{tenantUUID: tenantUUID, provider: provider}
	m.mu.RLock()
	defer m.mu.RUnlock()
	domains := m.cspDiscoveredDomains[key]
	result := make([]*CSPDiscoveredDomain, 0, len(domains))
	for _, d := range domains {
		if d.DisappearedAt != nil {
			continue
		}
		if filter.AvailableOnly && (d.HostCount <= 0 || d.InUseCount != 0) {
			continue
		}
		cp := *d
		cp.Metadata = make(map[string]any, len(d.Metadata))
		maps.Copy(cp.Metadata, d.Metadata)
		result = append(result, &cp)
	}
	sort.Slice(result, func(i, j int) bool {
		if !result[i].FirstSeenAt.Equal(result[j].FirstSeenAt) {
			return result[i].FirstSeenAt.Before(result[j].FirstSeenAt)
		}
		return result[i].ResourceID < result[j].ResourceID
	})
	return result, nil
}

func (m *MockCSPDiscoveredDomainsStore) GetLatestCSPDiscoveredDomainSnapshot(ctx context.Context, provider Provider) (*CSPDiscoveredDomainSnapshot, error) {
	if !provider.isValidProvider() {
		return nil, fmt.Errorf("invalid provider %q", provider)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	for i := len(m.cspDiscoveredDomainSnapshots) - 1; i >= 0; i-- {
		s := m.cspDiscoveredDomainSnapshots[i]
		if s.TenantUUID == tenantUUID && s.Provider == provider {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrCSPDiscoveredDomainNotFound
}
