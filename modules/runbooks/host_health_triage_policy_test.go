// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestHostSimpleHealthPolicies(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"default", "bmc"} {
		for _, state := range []string{"nil result", "nil report", "fail", "pass"} {
			route, state := route, state
			t.Run(route+"/"+state, func(t *testing.T) {
				t.Parallel()
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				var order []string
				check := func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
					order = append(order, "check")
					switch state {
					case "nil result":
						return nil, nil
					case "nil report":
						return &HealthCheckResult{}, nil
					case "pass":
						return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
					}
					return &HealthCheckResult{Results: &ResultsReport{Result: "FAIL"}}, nil
				}
				env.ExecuteWorkflow(func(ctx workflow.Context) (bool, error) {
					if route == "default" {
						r, e := triageDefaultProdRunbook(ctx, &Module{healthCheckImpl: check}, &TriageDefaultArgs{})
						return r.Success, e
					}
					r, e := triageBmcResetProdRunbook(ctx, &Module{healthCheckImpl: check, bmcResetImpl: func(workflow.Context, *Module, *BmcResetArgs) (*BmcResetResult, error) {
						order = append(order, "reset")
						return nil, nil
					}}, &TriageBmcResetArgs{config: &ClusterConfig{}, nodeID: "node"})
					return r.Success, e
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var got bool
				if err := env.GetWorkflowResult(&got); err != nil {
					t.Fatal(err)
				}
				wantOrder := []string{"check"}
				if route == "bmc" {
					wantOrder = []string{"reset", "check"}
				}
				if got != (state == "pass") || !reflect.DeepEqual(order, wantOrder) {
					t.Fatalf("result=%v order=%v", got, order)
				}
			})
		}
	}
}

func TestHostTemperatureHealthCancellation(t *testing.T) {
	t.Parallel()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var order []string
	m := bmcPowerModule(&mockCommandModule{executeCommandFunc: func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		order = append(order, "clear")
		return &command.ExecuteCommandResult{}, nil
	}})
	m.bmcPasswordResetImpl = func(workflow.Context, *Module, *bmcPasswordResetArgs) (*bmcPasswordResetResult, error) {
		order = append(order, "password")
		return nil, nil
	}
	m.healthCheckImpl = func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
		order = append(order, "health")
		return nil, temporal.NewCanceledError()
	}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		r, err := triageGpuTempHistoryProdRunbook(ctx, m, &TriageGpuTempHistoryArgs{config: bmcPowerConfig(), nodeID: "node-1"})
		if r != nil || !temporal.IsCanceledError(err) || err.Error() != "health check failed with error: canceled" {
			t.Errorf("result=%v error=%v", r, err)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"password", "clear", "health"}) {
		t.Fatal(order)
	}
}
