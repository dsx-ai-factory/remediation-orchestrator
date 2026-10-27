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

// These fixtures were recorded with unchanged parent production source. Replay
// compares every command payload and the complete protected partial outcome.
func TestHostBootRecoveryRecordedFailureHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_BOOT_FAILURE_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_BOOT_FAILURE_HISTORY_DIR to record or replay protected baseline histories")
	}
	scenarios := []string{"initial-error", "initial-unknown", "off-error", "on-error", "cancel-off", "cancel-on"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			replayHostHistory(t, directory, scenario, hostBootRecoveryFailureWorkflow)
		})
	}
}

func hostBootRecoveryFailureWorkflow(scenario string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &hostReplayExecutor{expected: expected}
		child, cancel := workflow.WithCancel(ctx)
		defer cancel()
		m := &Module{}
		reads := 0
		m.getPowerStateImpl = func(ctx workflow.Context, got *Module, a *GetPowerStateArgs) (*GetPowerStateResult, error) {
			if got != m || a.nodeID != "node-1" {
				return nil, fmt.Errorf("read callback arguments changed")
			}
			reads++
			args := []string{scenario}
			if scenario == "initial-error" {
				args = []string{"fail"}
			}
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(a.nodeID), Command: "synthetic-read", Args: args})
			state := "On"
			if scenario == "on-error" || scenario == "cancel-on" {
				state = "Off"
			}
			if scenario == "initial-unknown" {
				state = "Standby"
			}
			return &GetPowerStateResult{State: state}, err
		}
		m.setPowerStateImpl = func(ctx workflow.Context, got *Module, a *SetPowerStateArgs) (*SetPowerStateResult, error) {
			if got != m || a.nodeID != "node-1" {
				return nil, fmt.Errorf("set callback arguments changed")
			}
			args := []string{a.State}
			if scenario == "off-error" || scenario == "on-error" {
				args = append([]string{"fail"}, args...)
			}
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(a.nodeID), Command: "synthetic-set", Args: args})
			if scenario == "cancel-off" || scenario == "cancel-on" {
				cancel()
			}
			return &SetPowerStateResult{}, err
		}
		result, err := enhancedPowerCycleImpl(child, m, &EnhancedPowerCycleArgs{nodeID: "node-1", waitForLogin: true})
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return marshalErr
		}
		outcome := hostReplayOutcome{Result: raw}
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
		if outcome.Mismatch != "" {
			return fmt.Errorf("%s", outcome.Mismatch)
		}
		return err
	}
}
