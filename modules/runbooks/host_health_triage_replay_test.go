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

// These protected fixtures use a synthetic local harness. Historical marker
// versions were selected with recording overlays; they are not fleet recordings.
// Compare complete command payloads and outcomes as well as determinism.
func TestHostHealthTriageRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_BOUNDARY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_BOUNDARY_HISTORY_DIR to replay protected baseline histories")
	}
	scenarios := []string{"health", "health-legacy", "health-v1", "triage", "triage-legacy", "triage-supported-legacy", "triage-v1", "triage-old-settle"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			replayHostHistory(t, directory, scenario, hostHealthTriageReplayWorkflow)
		})
	}
}

func hostHealthTriageReplayWorkflow(scenario string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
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
		c.HealthCheckScriptPath = "/opt/operator/health.py"
		m.healthCheckImpl = healthCheckProdRunbook
		m.powerResetNodeImpl = powerResetNode
		if scenario == "triage-supported-legacy" || scenario == "triage-v1" {
			m.featureFlags = featureflags.NewMockFeatureFlags(map[string]bool{"healthcheck_via_ssh": true})
		}
		switch route {
		case "health":
			result, err = healthCheckProdRunbook(ctx, m, &HealthCheckArgs{config: c, nodeID: "node-1", directSSH: true})
		case "triage", "triage-supported":
			result, err = triageAttemptPowerCycle(ctx, m, &TriageAttemptPowerCycleArgs{config: c, nodeID: "node-1"})
		default:
			return fmt.Errorf("unknown scenario %s", scenario)
		}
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
