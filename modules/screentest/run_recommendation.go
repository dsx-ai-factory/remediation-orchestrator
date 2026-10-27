// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

// Canonical run-level recommendation values written to
// screentest_run_analyses.recommendation by the run-level analysis workflow.
// The Starlark CHOICES dict in run_recommendation.star is the agent-side
// mirror of this set; a CHECK constraint enforces it at the DB.
const (
	RunRecommendationRetest           = "RETEST"
	RunRecommendationEscalateHardware = "ESCALATE_HARDWARE"
	RunRecommendationHold             = "HOLD_FOR_INVESTIGATION"
)

// validRunRecommendations is the canonical run-level recommendation set,
// shared by the agent recommendation flow (defense-in-depth validation against
// script drift) and downstream readers.
var validRunRecommendations = map[string]struct{}{
	RunRecommendationRetest:           {},
	RunRecommendationEscalateHardware: {},
	RunRecommendationHold:             {},
}

// IsValidRunRecommendation returns true when r is one of the canonical
// run-level recommendations. The agent.execute() runtime enforces the choices
// contract via its function-call schema; this helper provides defense-in-depth
// at the Go boundary against script-side drift, paired with the DB CHECK constraint.
func IsValidRunRecommendation(r string) bool {
	_, ok := validRunRecommendations[r]
	return ok
}
