// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The phase graph: deriving and validating the structure the spec declares.
// Everything here runs once at spec load, never per node
package touchless

import (
	"fmt"
	"slices"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// invertEdges turns the phases' passing edges into a prerequisite map, and
// enforces that the edges never loop: an edge says where a node goes next,
// the inverse says what a phase is owed, and deriving one from the other is
// what keeps them from drifting apart. Two phases may share a successor here
// — the parse refuses merges for the readiness gate; this function only
// keeps the inversion total. A cycle is the one shape rejected here, because
// a node on it would retest forever.
//
//workflowcheck:ignore ranges a map only to sort each entry; the result is ordered
func invertEdges(phases []phaseSpec) (map[pipeline.PhaseType][]pipeline.PhaseType, error) {
	needs := make(map[pipeline.PhaseType][]pipeline.PhaseType, len(phases))
	defined := make(map[pipeline.PhaseType]bool, len(phases))
	for _, phase := range phases {
		if defined[phase.Name] {
			return nil, fmt.Errorf("phase %q is defined more than once", phase.Name)
		}
		needs[phase.Name] = nil
		defined[phase.Name] = true
	}

	successor := make(map[pipeline.PhaseType]pipeline.PhaseType, len(phases))
	for _, phase := range phases {
		if phase.OnPassTo == "" {
			continue
		}
		if !defined[phase.OnPassTo] {
			return nil, errUndefinedSuccessor(phase.Name, phase.OnPassTo)
		}
		successor[phase.Name] = phase.OnPassTo
		needs[phase.OnPassTo] = append(needs[phase.OnPassTo], phase.Name)
	}

	// successor means the passing edge only (failures target roles, retries
	// traverse nothing), so each phase has at most one successor and walking
	// the chain until it ends or revisits is a complete cycle check
	for _, phase := range phases {
		visited := map[pipeline.PhaseType]bool{phase.Name: true}
		for current := phase.Name; ; {
			next, ok := successor[current]
			if !ok {
				break
			}
			if visited[next] {
				return nil, fmt.Errorf("phase edges contain a cycle through %q; a node on it would retest forever", next)
			}
			visited[next] = true
			current = next
		}
	}

	for phase := range needs {
		slices.Sort(needs[phase])
	}
	return needs, nil
}

// resolveNextPhaseRoles fills in each phase's next-phase role, so routing can
// execute a declared move without re-reading the phase list per node
func resolveNextPhaseRoles(phases []phaseSpec) ([]phaseSpec, error) {
	roleOf, err := rolesByName(phases)
	if err != nil {
		return nil, err
	}
	resolved := make([]phaseSpec, 0, len(phases))
	for _, phase := range phases {
		if phase.OnPassTo != "" {
			role, ok := roleOf[phase.OnPassTo]
			if !ok {
				return nil, errUndefinedSuccessor(phase.Name, phase.OnPassTo)
			}
			phase.NextPhaseRole = role
		}
		resolved = append(resolved, phase)
	}
	return resolved, nil
}

// validateDeclaredPassMechanisms checks each declared mechanism against the
// phases' roles. The mechanism could be derived at run time and would be right
// today; declaring it turns a later role edit into a load-time error naming
// both halves of the contradiction instead of a silent behavior change. It
// reads each phase's NextPhaseRole, so resolveNextPhaseRoles must run first
func validateDeclaredPassMechanisms(phases []phaseSpec) error {
	for _, phase := range phases {
		if phase.OnPassTo == "" {
			// a phase with no passing edge must be a declared terminal; a
			// dead end would strand every node that passes it
			if phase.OnPassToGraduationRole == "" {
				return fmt.Errorf("phase %q declares no on_pass edge and no terminal to_role, so a passing node has no defined future; to finish in place, declare to_role naming the phase's own role", phase.Name)
			}
			if phase.OnPassMechanism != "" {
				return fmt.Errorf("phase %q is terminal but declares pass mechanism %q; a terminal move is implied by to_role", phase.Name, phase.OnPassMechanism)
			}
			// where the terminal to_role may point is a taxonomy question;
			// deriveRoles owns it
			continue
		}
		if phase.NextPhaseRole == "" {
			// an unresolved next-phase role here is a producer bug, not a spec error:
			// comparing against the empty role would let a move arm pass whenever
			// the roles merely differ from ""
			return fmt.Errorf("phase %q: pass mechanisms validated before next-phase roles resolved", phase.Name)
		}
		sameRole := phase.Role == phase.NextPhaseRole
		switch phase.OnPassMechanism {
		case "":
			return fmt.Errorf("phase %q declares an on_pass edge but no pass mechanism; declare via: history or via: move", phase.Name)
		case passMechanismHistory:
			if !sameRole {
				return fmt.Errorf("phase %q declares via: history to %q, but they hold roles %q and %q; a role change requires a move",
					phase.Name, phase.OnPassTo, phase.Role, phase.NextPhaseRole)
			}
		case passMechanismMove:
			if sameRole {
				return fmt.Errorf("phase %q declares via: move to %q, but both hold role %q; an unchanged role requires history",
					phase.Name, phase.OnPassTo, phase.Role)
			}
		default:
			return fmt.Errorf("phase %q declares unknown pass mechanism %q", phase.Name, phase.OnPassMechanism)
		}
	}
	return nil
}

func rolesByName(phases []phaseSpec) (map[pipeline.PhaseType]string, error) {
	roleOf := make(map[pipeline.PhaseType]string, len(phases))
	for _, phase := range phases {
		if _, defined := roleOf[phase.Name]; defined {
			return nil, fmt.Errorf("phase %q is defined more than once", phase.Name)
		}
		roleOf[phase.Name] = phase.Role
	}
	return roleOf, nil
}

func errUndefinedSuccessor(from, to pipeline.PhaseType) error {
	return fmt.Errorf("phase %q advances to %q, which the spec does not define", from, to)
}
