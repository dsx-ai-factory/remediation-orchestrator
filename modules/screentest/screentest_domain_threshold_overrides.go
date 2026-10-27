// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// This file centralizes pipeline domain threshold override policy so every
// operator entrypoint applies the same feature-level phase allowlist.

package screentest

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func thresholdOverridePhases(scope pipeline.PipelineScope) ([]pipeline.PhaseType, error) {
	phases, err := pipeline.RegisteredPhases(scope)
	if err != nil {
		return nil, err
	}
	allowed := make([]pipeline.PhaseType, 0, len(phases))
	for _, phase := range phases {
		// SNST validates individual nodes, not a minimum-size launch cohort.
		if phase.ScopeLevel == pipeline.ScopeLevelDomain && phase.Name != pipeline.PhaseSNST {
			allowed = append(allowed, phase.Name)
		}
	}
	return allowed, nil
}

// validateThresholdOverridePhases is the shared boundary every
// override-create caller routes through before writing, so it normalizes phases in
// place (mutating the caller's slice) rather than requiring each caller to normalize
// separately before reaching this point.
func validateThresholdOverridePhases(scope pipeline.PipelineScope, phases []pipeline.PhaseType) error {
	if len(phases) == 0 {
		return fmt.Errorf("phases are required")
	}

	allowedPhases, err := thresholdOverridePhases(scope)
	if err != nil {
		return err
	}
	allowed := make(map[pipeline.PhaseType]bool, len(allowedPhases))
	for _, phase := range allowedPhases {
		allowed[phase] = true
	}
	seen := make(map[pipeline.PhaseType]bool, len(phases))
	for i, phase := range phases {
		phase = pipeline.NormalizePhaseToken(string(phase))
		phases[i] = phase
		if !allowed[phase] {
			return fmt.Errorf("phase %q does not support domain threshold overrides in pipeline %s/%s", phase, scope.ScriptName, scope.EntrypointName)
		}
		if seen[phase] {
			return fmt.Errorf("phase %q is duplicated", phase)
		}
		seen[phase] = true
	}
	return nil
}
