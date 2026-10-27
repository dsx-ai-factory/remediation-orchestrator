// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// These protected fixtures use a synthetic local harness. Historical marker
// versions were selected with recording overlays; they are not fleet recordings.
// Compare complete command payloads and outcomes as well as determinism.
func TestHostGPUResetRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_BOUNDARY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_BOUNDARY_HISTORY_DIR to replay protected baseline histories")
	}
	scenarios := []string{"gpu", "gpu-default"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			replayHostHistory(t, directory, scenario, hostGPUResetReplayWorkflow)
		})
	}
}

func hostGPUResetReplayWorkflow(scenario string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &hostReplayExecutor{expected: expected}
		m := &Module{command: e, lockGPUServicesImpl: lockGPUServicesImpl, unlockGPUServicesImpl: unlockGPUServicesImpl}
		result, err := GPUResetImpl(ctx, m, &GPUResetArgs{config: &ClusterConfig{GPUsPerNode: "1"}, nodeID: "node-1"})
		serialized, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return marshalErr
		}
		outcome := hostReplayOutcome{Result: serialized}
		if err != nil {
			outcome.Error = err.Error()
		}
		if e.mismatch != nil {
			outcome.Mismatch = e.mismatch.Error()
		}
		if expected != nil && e.calls != len(expected) {
			outcome.Mismatch = fmt.Sprintf("commands consumed=%d expected=%d", e.calls, len(expected))
		}
		observed(outcome)
		if expected != nil && e.calls != len(expected) {
			return fmt.Errorf("commands consumed=%d expected=%d", e.calls, len(expected))
		}
		return err
	}
}
