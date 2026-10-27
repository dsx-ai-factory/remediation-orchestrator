// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

// Protected fixtures were recorded with parent production source. Compare the
// entire command payload and outcome, not only Temporal command determinism.
func TestHostBootRecoveryRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_BOUNDARY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_BOUNDARY_HISTORY_DIR to replay protected baseline histories")
	}
	scenarios := []string{"enhanced", "enhanced-legacy", "enhanced-v1"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			replayHostHistory(t, directory, scenario, hostBootRecoveryReplayWorkflow)
		})
	}
}

func hostBootRecoveryReplayWorkflow(scenario string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &hostReplayExecutor{expected: expected}
		m := &Module{command: e, nodeRegistry: &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{{Hostname: "node.example.test", DatacenterNodeID: "node-1"}}}, featureFlags: featureflags.NewMockFeatureFlags(nil), maestroGroup: "operators"}
		c := &ClusterConfig{BmcNetwork: "example.test", BmcRedfishUser: "operator", BmcOperationWait: "1ms", BmcRecoveryWait: "1ms", RebootPollInterval: "1ms"}
		m.getControlHostImpl = func(workflow.Context, *Module, *getControlHostArgs) (*getControlHostResult, error) {
			return &getControlHostResult{node: &noderegistry.DatacenterNode{DatacenterNodeID: "control-1"}}, nil
		}
		m.bmcPasswordResetImpl = func(ctx workflow.Context, _ *Module, _ *bmcPasswordResetArgs) (*bmcPasswordResetResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{Command: "synthetic-password"})
			return &bmcPasswordResetResult{}, err
		}
		var err error
		var result any
		route := scenario
		for _, suffix := range []string{"-old-count", "-old-flag", "-old-settle", "-legacy", "-v1", "-default"} {
			route = strings.TrimSuffix(route, suffix)
		}
		if route != "enhanced" {
			return fmt.Errorf("unknown scenario %s", scenario)
		}
		m.waitForLoginImpl = waitForLoginImpl
		m.setPowerStateImpl = setPowerStateImpl
		count := 0
		m.getPowerStateImpl = func(ctx workflow.Context, _ *Module, _ *GetPowerStateArgs) (*GetPowerStateResult, error) {
			count++
			_, queryErr := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{Command: "synthetic-power-state"})
			state := "Off"
			if count > 1 {
				state = "On"
			}
			return &GetPowerStateResult{State: state}, queryErr
		}
		result, err = enhancedPowerCycleImpl(ctx, m, &EnhancedPowerCycleArgs{config: c, nodeID: "node-1", waitForLogin: true})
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
