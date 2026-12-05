// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

func setupTestModule(t *testing.T) *Module {
	mockCommand := commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
		commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
			NodeID:  "wrong-route",
			Command: "ip --json route",
		}): {
			Result: &command.ExecuteCommandResult{
				Stdout: `[{"dst":"0.0.0.0/0","gateway":"192.0.2.10","dev":"eth0","flags":[]}]`,
			},
			Error: nil,
		},
		commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
			NodeID:  "right-route",
			Command: "ip --json route",
		}): {
			Result: &command.ExecuteCommandResult{
				Stdout: `[
					{"dst":"default","gateway":"192.0.2.10","dev":"eth0","flags":[]},
					{"dst":"192.0.2.10/31","dev":"eth0","protocol":"kernel","scope":"link","prefsrc":"192.0.2.11","flags":[]},
					{"dst":"198.18.0.0/18","gateway":"198.51.100.1","dev":"eth1","flags":[]},
					{"dst":"198.51.100.0","dev":"eth0","scope":"link","flags":[]},
					{"dst":"198.51.100.1","dev":"eth1","scope":"link","flags":[]}
				]`,
			},
			Error: nil,
		},
	})
	m := Module{
		command: mockCommand,
	}
	return &m
}

func TestModuleConfig_GetControlHost(t *testing.T) {
	m := setupTestModule(t)

	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		configWithNoControlHost := ClusterConfig{}
		_, err := m.getControlHostImpl(ctx, m, &getControlHostArgs{
			config: &configWithNoControlHost,
		})
		if err == nil {
			t.Errorf("no error returned for a cluster with no control host")
		}

		configWithControlHost := ClusterConfig{
			BmcRoute:         "198.18.0.0/18",
			ControlHostnames: []NodeHostname{"wrong-route", "right-route"},
		}

		res, err := m.getControlHostImpl(ctx, m, &getControlHostArgs{
			config: &configWithControlHost,
		})
		if err != nil {
			t.Errorf("error getting control_host for cluster with control host %v", err)
		}
		if res.node.Hostname != "right-route" {
			t.Errorf("did not get expected control_host for cluster")
		}

		configWithNoCorrectControlHost := ClusterConfig{
			BmcRoute:         "198.18.0.0/18",
			ControlHostnames: []NodeHostname{"wrong-route"},
		}
		_, err = m.getControlHostImpl(ctx, m, &getControlHostArgs{
			config: &configWithNoCorrectControlHost,
		})
		if err == nil {
			t.Errorf("no error returned for a cluster with no control host with correct BMC route")
		}
		return nil
	})
}
