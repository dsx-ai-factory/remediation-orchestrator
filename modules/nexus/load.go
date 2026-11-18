// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// FromDescriptions constructs a module for direct Go callers from supplied metadata.
// It does not start or query shared discovery. Calls to services without a supplied
// description fail normally. Each call records its description for workflow replay.
func FromDescriptions(w worker.Worker, cfg ModuleConfig, descriptions []nexusdiscovery.ServiceDescription) (*Module, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	loaded := make(map[nexuslifecycle.Service]nexusdiscovery.Description, len(cfg.Services))
	for _, d := range descriptions {
		svc := nexuslifecycle.Service{Endpoint: d.Endpoint, Name: d.Service}
		if !cfg.Allows(svc) {
			return nil, fmt.Errorf("description for unconfigured Nexus service %q", svc.String())
		}
		if err := d.Validate(svc.Name); err != nil {
			return nil, err
		}
		if _, exists := loaded[svc]; exists {
			return nil, fmt.Errorf("duplicate loaded Nexus module %q", svc.String())
		}
		// Keep the module immutable even if the caller reuses the input snapshot.
		d.Methods = append([]string(nil), d.Methods...)
		loaded[svc] = d.Description
	}
	m := newModule(w, cfg)
	m.descriptions = loaded
	return m, nil
}

func checkCapacity(st *runState) error {
	st.pending = slices.DeleteFunc(st.pending, func(f workflow.Future) bool { return f.IsReady() })
	if len(st.pending) >= maxConcurrentCalls {
		return fmt.Errorf("this run already has %d Nexus calls in flight, the most Temporal allows; "+
			"bound the fan-out, for example with patterns.pool(..., concurrency = %d)", len(st.pending), maxConcurrentCalls)
	}
	return nil
}

func (m *Module) description(ctx workflow.Context, svc nexuslifecycle.Service, result nexusdiscovery.LookupResult) (nexusdiscovery.Description, error) {
	if m.lookup == nil {
		// Direct Go callers supply metadata with FromDescriptions. Record each
		// observation so replacement metadata cannot change workflow replay.
		encoded := workflow.SideEffect(ctx, func(workflow.Context) any { return m.descriptions[svc] })
		if err := encoded.Get(&result.Description); err != nil {
			return nexusdiscovery.Description{}, err
		}
		result.Ready = result.Description.ProtocolVersion != 0
	}
	if result.Exhausted {
		return nexusdiscovery.Description{}, fmt.Errorf("Nexus discovery for service %q exhausted its four-hour retry budget; the service may be unavailable or misconfigured", svc.String())
	}
	if !result.Ready {
		return nexusdiscovery.Description{}, fmt.Errorf("Nexus service %q discovery is pending: it has never been successfully discovered in the current cache generation; it may be unavailable or misconfigured", svc.String())
	}
	if err := result.Description.Validate(svc.Name); err != nil {
		return nexusdiscovery.Description{}, err
	}
	return result.Description, nil
}
