// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestPipelineVocabularyStringValues pins the serialized values consumed by
// Starlark workflows. A renamed value would break existing workflow callers.
func TestPipelineVocabularyStringValues(t *testing.T) {
	cases := []struct {
		name     string
		got      string
		expected string
	}{
		// TRANSITION.* (NodeTransitionType)
		{"PHASE_STARTED", string(NodeTransitionPhaseStarted), "PHASE_STARTED"},
		{"PHASE_PASSED", string(NodeTransitionPhasePassed), "PHASE_PASSED"},
		{"PHASE_FAILED", string(NodeTransitionPhaseFailed), "PHASE_FAILED"},
		{"PHASE_ERRORED", string(NodeTransitionPhaseErrored), "PHASE_ERRORED"},
		{"PHASE_SKIPPED", string(NodeTransitionPhaseSkipped), "PHASE_SKIPPED"},
		{"PHASE_CANCELED", string(NodeTransitionPhaseCanceled), "PHASE_CANCELED"},
		{"EXCLUDED", string(NodeTransitionExcluded), "EXCLUDED"},
		{"MOVED_TO_NEXT_PHASE_RESERVATION", string(NodeTransitionMovedToNextPhaseReservation), "MOVED_TO_NEXT_PHASE_RESERVATION"},
		{"ROUTED_TO_BREAKFIX", string(NodeTransitionRoutedToBreakfix), "ROUTED_TO_BREAKFIX"},
		{"ROUTED_TO_UNHEALTHY", string(NodeTransitionRoutedToUnhealthy), "ROUTED_TO_UNHEALTHY"},
		{"MOVED_TO_HEALTHY", string(NodeTransitionMovedToHealthy), "MOVED_TO_HEALTHY"},

		// STATUS.* (PhaseStatusType)
		{"STATUS_NONE", string(PhaseStatusNone), "NONE"},
		{"STATUS_DISCOVERED", string(PhaseStatusDiscovered), "DISCOVERED"},
		{"STATUS_IN_PROGRESS", string(PhaseStatusInProgress), "IN_PROGRESS"},
		{"STATUS_PASSED", string(PhaseStatusPassed), "PASSED"},
		{"STATUS_FAILED", string(PhaseStatusFailed), "FAILED"},
		{"STATUS_ERRORED", string(PhaseStatusErrored), "ERRORED"},
		{"STATUS_SKIPPED", string(PhaseStatusSkipped), "SKIPPED"},
		// spec files write these strings; a renamed value orphans every spec
		{"LAUNCH_MODE_ALL_OR_NOTHING", string(LaunchModeAllOrNothing), "all_or_nothing"},
		{"LAUNCH_MODE_AVAILABLE", string(LaunchModeAvailable), "available"},
		{"STATUS_CANCELED", string(PhaseStatusCanceled), "CANCELED"},

		// PHASE.* (PhaseType)
		{"PHASE_NONE", string(PhaseNone), "NONE"},
		{"PHASE_SNST", string(PhaseSNST), "SNST"},
		{"PHASE_MNST", string(PhaseMNST), "MNST"},
		{"PHASE_MRST", string(PhaseMRST), "MRST"},
		{"PHASE_WLST", string(PhaseWLST), "WLST"},
		{"PHASE_FAST_IN_DOMAIN", string(PhaseFastInDomain), "FAST_IN_DOMAIN"},
		{"PHASE_FAST_CROSS_DOMAIN", string(PhaseFastCrossDomain), "FAST_CROSS_DOMAIN"},

		// REASON.* (ReasonCodeType)
		{"REASON_NONE", string(ReasonCodeNone), "NONE"},
		{"REASON_SLURM_UNHEALTHY", string(ReasonCodeSlurmUnhealthy), "SLURM_UNHEALTHY"},
		{"REASON_NODE_LOCKED", string(ReasonCodeNodeLocked), "NODE_LOCKED"},
		{"REASON_NODE_NOT_ELIGIBLE", string(ReasonCodeNodeNotEligible), "NODE_NOT_ELIGIBLE"},
		{"REASON_FAILURE_CAP_EXCEEDED", string(ReasonCodeFailureCapExceeded), "FAILURE_CAP_EXCEEDED"},
	}

	for _, c := range cases {
		if c.got != c.expected {
			t.Errorf("%s: Go enum value %q != expected %q (workflow-facing string contract)", c.name, c.got, c.expected)
		}
	}
}

// TestEveryRegisteredPhaseIsInStarlarkContractFixture also covers registry entries
// absent from the string-value pins above. The synthetic PHASE fixture keeps the
// workflow vocabulary independent of the Go registry.
func TestEveryRegisteredPhaseIsInStarlarkContractFixture(t *testing.T) {
	starlarkPhases, err := parseStarlarkPhaseStruct(filepath.Join("testdata", "phase_vocabulary_contract.star"))
	if err != nil {
		t.Fatalf("parse PHASE struct: %v", err)
	}

	for _, pipeline := range RegisteredPipelines() {
		phases, err := RegisteredPhases(pipeline.Scope)
		if err != nil {
			t.Fatalf("RegisteredPhases(%s): %v", pipeline.ID, err)
		}
		for _, phase := range phases {
			if phase.Name == PhaseNone {
				continue
			}
			if !starlarkPhases[string(phase.Name)] {
				t.Errorf("%s registers phase %s, missing from PHASE in phase_vocabulary_contract.star",
					pipeline.ID, phase.Name)
			}
		}
	}
}

// parseStarlarkPhaseStruct reads path and returns the set of string values assigned
// inside the PHASE = struct(...) block. It is deliberately narrow: it only needs to
// parse this one struct shape, not general Starlark.
func parseStarlarkPhaseStruct(path string) (map[string]bool, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	fieldPattern := regexp.MustCompile(`^\s*[A-Z_]+\s*=\s*"([^"]*)"\s*,?\s*$`)
	values := make(map[string]bool)
	inStruct := false
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !inStruct {
			if strings.HasPrefix(strings.TrimSpace(line), "PHASE = struct(") {
				inStruct = true
			}
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), ")") {
			break
		}
		if match := fieldPattern.FindStringSubmatch(line); match != nil {
			values[match[1]] = true
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !inStruct {
		return nil, fmt.Errorf("parse PHASE struct: no \"PHASE = struct(\" block found in %s", path)
	}
	return values, nil
}
