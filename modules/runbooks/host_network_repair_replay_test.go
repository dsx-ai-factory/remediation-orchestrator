// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// These synthetic parent recordings preserve commands and outcomes across the
// extraction. The activity and dependency callbacks are controlled test seams.
func TestHostNetworkRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_NETWORK_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_NETWORK_HISTORY_DIR to replay protected parent histories")
	}
	scenarios := []string{"ib-success", "ib-down", "ib-health-failure", "ib-counter-failure", "firmware-false-alarm", "firmware-reset", "firmware-failure"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			replayHostHistory(t, directory, scenario, hostNetworkReplayWorkflow)
		})
	}
}

func hostNetworkReplayWorkflow(scenario string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &hostReplayExecutor{expected: expected}
		m := &Module{ssh: e}
		config := &ClusterConfig{}
		m.validateHostPresentImpl = func(ctx workflow.Context, _ *Module, a *validateHostPresentArgs) (*validateHostPresentResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(a.nodeID), Command: "synthetic-validate"})
			return &validateHostPresentResult{}, err
		}
		m.healthCheckImpl = func(ctx workflow.Context, _ *Module, a *HealthCheckArgs) (*HealthCheckResult, error) {
			r, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(a.nodeID), Command: "synthetic-health"})
			if err != nil {
				return nil, err
			}
			return &HealthCheckResult{Results: &ResultsReport{Result: r.Stdout}}, nil
		}
		m.powerResetNodeImpl = func(ctx workflow.Context, _ *Module, a *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(a.nodeID), Command: "synthetic-power"})
			return &PowerResetNodeResult{Success: true}, err
		}
		var result any
		var err error
		if strings.HasPrefix(scenario, "ib-") {
			result, err = triageIbInterface(ctx, m, &TriageIbInterfaceArgs{config: config, nodeID: "node-1"})
		} else {
			result, err = triageMlxFwResetProdRunbook(ctx, m, &TriageMlxFwResetArgs{config: config, nodeID: "node-1"})
		}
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
		return nil
	}
}
