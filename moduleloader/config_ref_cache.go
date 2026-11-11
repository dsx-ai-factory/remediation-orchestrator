// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"sync"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type configRefCacheKey struct {
	tenantID string
	ref      tenant.ConfigRef
}

// configRefCache lets callers reuse a costly per-tenant build until the
// tenant's config ref changes. It keeps only the latest ref per tenant, so
// memory stays bounded by the tenant count; a tenant whose calls alternate
// between two refs, such as a smoke test on a draft beside normal activity,
// rebuilds on each switch.
type configRefCache[V any] struct {
	mu              sync.Mutex
	entries         map[configRefCacheKey]V
	currentByTenant map[string]configRefCacheKey
}

func newConfigRefCache[V any]() *configRefCache[V] {
	return &configRefCache[V]{
		entries:         map[configRefCacheKey]V{},
		currentByTenant: map[string]configRefCacheKey{},
	}
}

// get returns the value cached for the tenant's config ref, building it on a
// miss. A zero ref has no stable identity, so its value is built and not
// cached. built reports whether the returned value came from this call's build.
func (c *configRefCache[V]) get(tenantID string, ref tenant.ConfigRef, build func() (V, error)) (value V, built bool, err error) {
	if ref.IsZero() {
		value, err = build()
		return value, err == nil, err
	}

	key := configRefCacheKey{tenantID: tenantID, ref: ref}
	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return cached, false, nil
	}
	c.mu.Unlock()

	value, err = build()
	if err != nil {
		return value, false, err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if cached, ok := c.entries[key]; ok {
		return cached, false, nil
	}
	if previous, ok := c.currentByTenant[tenantID]; ok && previous != key {
		delete(c.entries, previous)
	}
	c.entries[key] = value
	c.currentByTenant[tenantID] = key
	return value, true, nil
}
