// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The tick engine's preamble: what a tick must verify or fetch before any
// judgment has ground to stand on
package touchless

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"go.temporal.io/sdk/workflow"
)

// complete refuses a partially wired capability set at tick start, not at
// New — type registration legitimately builds an empty module, and a
// missing capability must be a named error, never a nil dereference mid-tick
//
//workflowcheck:ignore reflects over a struct's fields in declaration order; deterministic
func (d Deps) complete() error {
	fields := reflect.ValueOf(d)
	missing := make([]string, 0)
	for i := 0; i < fields.NumField(); i++ {
		if fields.Field(i).IsNil() {
			missing = append(missing, fields.Type().Field(i).Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("touchless module is missing capabilities: %s; refusing to tick half-wired", strings.Join(missing, ", "))
	}
	return nil
}

// resolveSpec parses the spec only. A pipeline's identity is the registered
// workflow the tick runs in, never derived from the spec, so one loaded
// module can run distinct specs under different entrypoints
func (m *Module) resolveSpec(raw map[string]any) (*pipelineSpec, error) {
	return parsePipelineSpec(raw, m.platform)
}

// requireOwnHandle refuses a primitive a missing tick or discovery input, or
// a discovery handle stamped for a different phase: every phase consumes
// only its own gate results
func requireOwnHandle(primitive string, phase phaseSpec, tick *TickContext, discovered *DiscoverResult) error {
	if tick == nil || discovered == nil {
		return fmt.Errorf("phase %s %s is missing its tick context or discovery input; refusing a producer bug", phase.Name, primitive)
	}
	if discovered.Phase != phase.Name {
		return fmt.Errorf("phase %s %s got a discovery handle stamped %s; a phase consumes only its own gate results", phase.Name, primitive, discovered.Phase)
	}
	return nil
}

// discoverAndClassify is the discovery primitive: a fetch, then a pure plan
// over what came back — the fetch-then-plan-then-perform shape every
// primitive composes
func (m *Module) discoverAndClassify(ctx workflow.Context, tick *TickContext, phase phaseSpec) (*DiscoverResult, []NotificationCondition, error) {
	if tick == nil {
		return nil, nil, fmt.Errorf("phase %s discovery is missing its tick context; refusing a producer bug", phase.Name)
	}
	if phase.Role == "" {
		return nil, nil, fmt.Errorf("phase %s names no role; discovery has nothing to read", phase.Name)
	}
	if phase.GroupingUnit == "" {
		return nil, nil, fmt.Errorf("phase %s names no grouping unit; classification has no level to label at", phase.Name)
	}
	read, err := m.placementForPhase(ctx, tick, phase)
	if err != nil {
		return nil, nil, err
	}
	facts, err := m.fetchPhaseCohort(ctx, tick, phase, read.byRole[phase.Role])
	if err != nil {
		return nil, nil, err
	}
	discovered, conditions, err := planDiscoveryCohort(phase, facts)
	if err != nil {
		return nil, nil, err
	}
	*tick.loggedPhase(phase.Name) = phaseLog{conditions: conditions}
	return discovered, conditions, nil
}

// fetchPhaseCohort reads the raw facts discovery decides over; a read error
// fails the whole tick — an outage must stop the pipeline, not thin its
// cohorts. BCM health and lock custody go through the tick's memo, since the
// stray scan reads the same platform state for an overlapping hostname set
func (m *Module) fetchPhaseCohort(ctx workflow.Context, tick *TickContext, phase phaseSpec, hostnames []string) (*cohortFacts, error) {
	hostnames = slices.Clone(hostnames)
	slices.Sort(hostnames)
	facts := &cohortFacts{hostnames: hostnames}
	if len(hostnames) == 0 {
		return facts, nil
	}
	idByHostname, err := lookupNodeIDs(ctx, tick, hostnames)
	if err != nil {
		return nil, fmt.Errorf("resolve node identities for role %s: %w", phase.Role, err)
	}
	facts.idByHostname = idByHostname
	// a node the registry cannot identify often has broken metadata behind it,
	// and a failed lookup on a node the plan will discard anyway must not be
	// able to fail the tick
	identified := make([]string, 0, len(hostnames))
	for _, hostname := range hostnames {
		if facts.idByHostname[hostname] != "" {
			identified = append(identified, hostname)
		}
	}
	if len(identified) == 0 {
		return facts, nil
	}
	classifications, err := tick.deps.Classifier.ClassifyNodes(ctx, identified, phase.GroupingUnit)
	if err != nil {
		return nil, fmt.Errorf("classify %d nodes for role %s: %w", len(identified), phase.Role, err)
	}
	facts.classifications = classifications
	bcmUnavailable, lockHolders, err := platformHoldsFor(ctx, tick, phase.Name, identified)
	if err != nil {
		return nil, fmt.Errorf("read node state for role %s: %w", phase.Role, err)
	}
	facts.lockHolders = lockHolders
	facts.bcmUnavailable = bcmUnavailable
	refs := make([]NodeRef, 0, len(identified))
	for _, hostname := range identified {
		refs = append(refs, NodeRef{Hostname: hostname, DatacenterNodeID: idByHostname[hostname]})
	}
	walked, err := m.walkedByHostname(ctx, tick, refs)
	if err != nil {
		return nil, err
	}
	facts.owedHere = make(map[string]bool, len(identified))
	for _, hostname := range identified {
		facts.owedHere[hostname] = walked[hostname].ownedBy(phase)
	}
	return facts, nil
}
