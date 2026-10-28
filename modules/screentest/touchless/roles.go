// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Classing the spec's roles, once at load; nothing here runs per tick or
// per node
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// roleClass is a spec role's one class: where the role's occupants stand
// relative to the pipeline, and — on the failure destinations — whether the
// pipeline waits for them
type roleClass string

const (
	// a phase runs in the role; occupants are the pipeline's to judge
	roleClassTesting roleClass = "testing"
	// a terminal to_role no phase runs in; occupants are graduates, owed
	// nothing
	roleClassGraduationTarget roleClass = "graduation_target"
	// an on_fail target the pipeline waits for: groups hold for its
	// occupant, bounded by the record's wait
	roleClassAwaitedFailure roleClass = "awaited_failure"
	// the "never" on_fail target: occupants owe their groups nothing and
	// record so
	roleClassUnhealthyFailure roleClass = "unhealthy_failure"
)

// allRoleClasses is the vocabulary's canonical list, for anything that needs
// to range the whole vocabulary; the consumer switches themselves fail
// closed, so a new class cannot land without a verdict at every consumer
var allRoleClasses = []roleClass{
	roleClassTesting, roleClassGraduationTarget,
	roleClassAwaitedFailure, roleClassUnhealthyFailure,
}

// returnPolicy is an on_fail edge's declared meaning for a returned node,
// required on every edge to an awaited destination so it is never
// defaulted. A return with no fresh exit still stands exhausted in its role,
// so the failure route sends it back
type returnPolicy string

const (
	// returnCredit settles the routed test on the remediation system's exit
	// attestation: evidence-backed, never a minted pass — the failed record
	// stands and the node advances without a rerun
	returnCredit returnPolicy = "credit"
	// returnRetestPhase reruns the phase for the returnee's whole grouping
	// unit instead of settling the routed test on remediation's word
	returnRetestPhase returnPolicy = "retest_phase"
)

var allReturnPolicies = []returnPolicy{returnCredit, returnRetestPhase}

// role is one spec role's whole record: the class, and on an awaited
// failure destination the declared hold window — distinct from the config's
// RoleIntakePolicy, which is the receiving owner's requirement. What a
// return from the role means is the routing edge's declaration, not the role's
type role struct {
	name  string
	class roleClass
	wait  time.Duration
}

// deriveRoles classes what phase usage alone can class — testing roles and
// graduation targets — and refuses the overlaps by name. Failure
// destinations leave unclassed: their class is the hold policy's to declare
func deriveRoles(specName string, phases []phaseSpec) (map[string]role, map[string]bool, error) {
	roles := map[string]role{}
	failureDestinations := map[string]bool{}
	// phaseByRole names one phase per testing role, for error messages
	phaseByRole := map[string]pipeline.PhaseType{}
	for _, phase := range phases {
		roles[phase.Role] = role{name: phase.Role, class: roleClassTesting}
		if _, taken := phaseByRole[phase.Role]; !taken {
			phaseByRole[phase.Role] = phase.Name
		}
	}
	for _, phase := range phases {
		for _, granularity := range slices.Sorted(maps.Keys(phase.OnFailEdges)) {
			target := phase.OnFailEdges[granularity].ToRole
			if roles[target].class == roleClassTesting {
				return nil, nil, fmt.Errorf("pipeline spec %s: phase %s routes failures to role %q, which is phase %s's testing role; a failure destination must be a handoff role",
					specName, phase.Name, target, phaseByRole[target])
			}
			failureDestinations[target] = true
		}
	}
	for _, phase := range phases {
		if phase.OnPassToGraduationRole == "" {
			continue
		}
		if roles[phase.OnPassToGraduationRole].class == roleClassTesting {
			if phase.OnPassToGraduationRole != phase.Role {
				return nil, nil, fmt.Errorf("pipeline spec %s: phase %s declares terminal to_role %q, which is phase %s's testing role; a terminal to_role must name the phase's own role or a role no phase runs in",
					specName, phase.Name, phase.OnPassToGraduationRole, phaseByRole[phase.OnPassToGraduationRole])
			}
			// finish-in-place: the role stays a testing role, no graduation
			// target is minted
			continue
		}
		if failureDestinations[phase.OnPassToGraduationRole] {
			return nil, nil, fmt.Errorf("pipeline spec %s: role %q is phase %s's graduation target and also an on_fail destination; a role takes exactly one class",
				specName, phase.OnPassToGraduationRole, phase.Name)
		}
		roles[phase.OnPassToGraduationRole] = role{name: phase.OnPassToGraduationRole, class: roleClassGraduationTarget}
	}
	return roles, failureDestinations, nil
}

// holdPolicyNever is the "never" entry: the role's occupants owe their groups nothing
const holdPolicyNever = "never"

var holdPolicyKeys = []string{"wait_seconds"}

// parseHoldPolicy reads the spec's hold policy toward each failure
// destination, and toward each role a destination's owner holds nodes in while
// repairing them — wait (a wait_seconds entry) or "never" (unhealthy) — and
// writes each role's classed record. One vocabulary on purpose:
// everything a handoff role's semantics decide derives from whether the
// pipeline waits for it
//
//workflowcheck:ignore iterates sorted entry names; no order is observable in the result
func parseHoldPolicy(raw map[string]any, spec *pipelineSpec, failureDestinations map[string]bool) error {
	entries := map[string]any{}
	if rawPolicy, present := raw["hold_policy"]; present {
		var ok bool
		entries, ok = rawPolicy.(map[string]any)
		if !ok {
			return fmt.Errorf("pipeline spec %s: hold_policy must be a dict of role entries", spec.Name)
		}
	}
	seen := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(entries)) {
		// matched trimmed, like the suite keys: a padded key would
		// otherwise class a role no failure route resolves against
		name := strings.TrimSpace(key)
		if name == "" {
			return fmt.Errorf("pipeline spec %s: hold_policy names an empty role", spec.Name)
		}
		// two keys landing on one trimmed name would silently keep
		// whichever entry sorts last
		if seen[name] {
			return fmt.Errorf("pipeline spec %s: hold_policy names role %q twice", spec.Name, name)
		}
		seen[name] = true
		if spec.roles[name].class == roleClassGraduationTarget {
			return fmt.Errorf("pipeline spec %s: hold_policy names graduation target %q; hold_policy covers failure destinations only — graduated evidence owes nothing", spec.Name, name)
		}
		// a role no route targets is where a destination's owner keeps the
		// node while it repairs it, so the node stays one to wait for; its
		// binding is still required, which keeps a misspelled key loud
		if spec.roles[name].class == roleClassTesting {
			return fmt.Errorf("pipeline spec %s: hold_policy names testing role %q; hold_policy only applies to failure roles, and a phase runs in this one", spec.Name, name)
		}
		switch entry := entries[key].(type) {
		case string:
			if entry != holdPolicyNever {
				return fmt.Errorf("pipeline spec %s: hold_policy for %q must be %q or a dict, got %q", spec.Name, name, holdPolicyNever, entry)
			}
			spec.roles[name] = role{name: name, class: roleClassUnhealthyFailure}
		case map[string]any:
			if err := rejectUnknownKeys(entry, holdPolicyKeys, fmt.Sprintf("hold_policy %q", name)); err != nil {
				return err
			}
			if _, declared := entry["wait_seconds"]; !declared {
				return fmt.Errorf("pipeline spec %s: hold_policy for %q declares no wait_seconds; declare the wait or mark the role %q", spec.Name, name, holdPolicyNever)
			}
			seconds, wholeOK := integerValue(entry["wait_seconds"])
			if !wholeOK {
				return fmt.Errorf("pipeline spec %s: hold_policy for %q: wait_seconds must be a whole number of seconds, got %v", spec.Name, name, entry["wait_seconds"])
			}
			if !fitsWholeSeconds(seconds) {
				return fmt.Errorf("pipeline spec %s: hold_policy for %q: wait_seconds %d does not fit in a duration; the magnitude cap is %d", spec.Name, name, seconds, maxWholeSeconds)
			}
			wait := time.Duration(seconds) * time.Second
			// a wait with no positive window would hold its groups forever
			if wait <= 0 {
				return fmt.Errorf("pipeline spec %s: hold_policy for %q: an awaited handoff role needs a positive wait_seconds, got %v", spec.Name, name, wait)
			}
			spec.roles[name] = role{name: name, class: roleClassAwaitedFailure, wait: wait}
		default:
			return fmt.Errorf("pipeline spec %s: hold_policy for %q must be %q or a dict, got %T", spec.Name, name, holdPolicyNever, entry)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(failureDestinations)) {
		if _, classed := spec.roles[name]; !classed {
			return fmt.Errorf("pipeline spec %s: failure route targets role %q but hold_policy has no entry for it; declare its wait or mark it %q", spec.Name, name, holdPolicyNever)
		}
	}
	return nil
}

// validateReturnPolicies pairs each on_fail edge's on_return with its
// destination's class: an awaited destination's edge must say what a return
// means, a "never" one has none. A terminal phase's edge may not credit, since
// nothing after it would test the returned node
//
//workflowcheck:ignore iterates sorted granularities; no order is observable in the result
func validateReturnPolicies(spec *pipelineSpec) error {
	for _, phase := range spec.Phases {
		for _, granularity := range slices.Sorted(maps.Keys(phase.OnFailEdges)) {
			edge := phase.OnFailEdges[granularity]
			destination, err := spec.roleFor(edge.ToRole)
			if err != nil {
				return err
			}
			switch destination.class {
			case roleClassAwaitedFailure:
				if edge.OnReturn == "" {
					return fmt.Errorf("pipeline spec %s: phase %s routes failures to awaited destination %q without on_return; the edge states what a returned node means (%s)", spec.Name, phase.Name, edge.ToRole, joinTokens(allReturnPolicies))
				}
				if phase.Terminal() && edge.OnReturn == returnCredit {
					return fmt.Errorf("pipeline spec %s: terminal phase %s declares on_return %q toward %q; a credited return would graduate with nothing after it testing the node — use %q, or mark the destination %q if its occupants owe nothing", spec.Name, phase.Name, edge.OnReturn, edge.ToRole, returnRetestPhase, holdPolicyNever)
				}
				if edge.OnReturn == returnRetestPhase {
					// a later phase grouped finer would split the unit the reset
					// just brought back together
					for _, later := range spec.Phases {
						if spec.phaseAdvancesTo(phase.Name, later.Name) && later.GroupingUnit.finerThan(phase.GroupingUnit) {
							return fmt.Errorf("pipeline spec %s: phase %s declares on_return %q over %s units but later phase %s groups by %s; a reset unit must stay whole through every later phase", spec.Name, phase.Name, returnRetestPhase, phase.GroupingUnit, later.Name, later.GroupingUnit)
						}
					}
				}
			case roleClassUnhealthyFailure:
				if edge.OnReturn != "" {
					return fmt.Errorf("pipeline spec %s: phase %s declares on_return %q toward %q, which hold_policy marks %q; nothing returns from an unwaited destination — drop on_return or declare the wait", spec.Name, phase.Name, edge.OnReturn, edge.ToRole, holdPolicyNever)
				}
			default:
				return fmt.Errorf("failure destination %q resolved as class %q; refusing a producer bug", edge.ToRole, destination.class)
			}
		}
	}
	return nil
}
