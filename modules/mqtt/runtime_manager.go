// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
)

// ErrRuntimeConfigChanged means a tenant tried to load different settings for a
// runtime the manager already retains. The existing runtime is left alone.
var ErrRuntimeConfigChanged = errors.New("MQTT runtime configuration changed")

// RuntimeManager keeps one runtime per tenant within a process. Sharing a
// manager lets module loads reuse a broker connection and its subscriptions.
// Create it with NewRuntimeManager; retaining a runtime does not connect it.
//
// The first load supplies the runtime's dependencies and a copy of its settings.
// Later loads reuse it only when their settings match, so they cannot silently
// reconfigure a connection that other activities are using.
type RuntimeManager struct {
	mu       sync.Mutex
	runtimes map[uuid.UUID]*Runtime
}

// NewRuntimeManager creates an empty cache without contacting the broker or
// reading saved subscriptions. Connections are still opened by activities.
func NewRuntimeManager() *RuntimeManager {
	return &RuntimeManager{runtimes: make(map[uuid.UUID]*Runtime)}
}

// getOrCreate retains the first runtime loaded for a tenant. Each candidate must
// be newly constructed and unconnected, so discarding later candidates leaves
// the retained runtime's connection and callbacks untouched.
func (m *RuntimeManager) getOrCreate(tenantUUID uuid.UUID, candidate *Runtime) (*Runtime, error) {
	if m == nil {
		return nil, fmt.Errorf("mqtt: runtime manager is required")
	}
	if tenantUUID == uuid.Nil {
		return nil, fmt.Errorf("mqtt: runtime manager requires a nonzero tenant UUID")
	}
	if candidate == nil || candidate.cfg == nil {
		return nil, fmt.Errorf("mqtt: runtime manager requires MQTT configuration")
	}
	cfg := *candidate.cfg
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("mqtt: invalid configuration for tenant %s: %w", tenantUUID, err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runtimes == nil {
		return nil, fmt.Errorf("mqtt: runtime manager must be created with NewRuntimeManager")
	}
	if runtime := m.runtimes[tenantUUID]; runtime != nil {
		if *runtime.cfg != cfg {
			return nil, fmt.Errorf("mqtt: configuration changed for tenant %s: %w", tenantUUID, ErrRuntimeConfigChanged)
		}
		return runtime, nil
	}

	candidate.cfg = &cfg
	m.runtimes[tenantUUID] = candidate
	return candidate, nil
}
