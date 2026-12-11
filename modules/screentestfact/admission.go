// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/orchestration"
)

func (m *Module) acceptFact(ctx workflow.Context, fact map[string]any, reason string) (map[string]any, error) {
	return m.decideFact(ctx, fact, orchestration.Accepted, reason)
}

func (m *Module) skipFact(ctx workflow.Context, fact map[string]any, reason string) (map[string]any, error) {
	return m.decideFact(ctx, fact, orchestration.Skipped, reason)
}

// decideFact records the current callback's decision through the shared controller
// and returns the fact dictionary for the script to keep using.
func (m *Module) decideFact(ctx workflow.Context, fact map[string]any, state orchestration.IngestionState, reason string) (map[string]any, error) {
	if len(fact) == 0 {
		return nil, fmt.Errorf("context must contain a provider observation")
	}
	if _, err := m.SetIngestionDecision(ctx, state, reason); err != nil {
		return nil, err
	}
	return fact, nil
}
