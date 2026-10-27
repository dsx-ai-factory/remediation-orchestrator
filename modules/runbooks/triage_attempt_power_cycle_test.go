// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestTriageAttemptPowerCycle(t *testing.T) {
	tests := []struct {
		name            string
		args            TriageAttemptPowerCycleArgs
		powerResetErr   error
		healthCheckErr  error
		healthCheckPass bool
		passOnAttempt   int
		wantErr         bool
		errMsg          string
		expectedSuccess bool
	}{
		{
			name: "power cycle case with passing health check",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: &ClusterConfig{},
			},
			healthCheckPass: true,
			wantErr:         false,
			expectedSuccess: true,
		},
		{
			name: "power cycle case with failing health check",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: &ClusterConfig{},
			},
			healthCheckPass: false,
			wantErr:         false,
			expectedSuccess: false,
		},
		{
			name: "health check passes after settle retries",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: &ClusterConfig{},
			},
			passOnAttempt:   3,
			wantErr:         false,
			expectedSuccess: true,
		},
		{
			name: "power reset fails",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: &ClusterConfig{},
			},
			powerResetErr: fmt.Errorf("power reset failed"),
			wantErr:       true,
			errMsg:        "triage attempt power cycle failed - power reset node: power reset failed",
		},
		{
			name: "health check fails",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: &ClusterConfig{},
			},
			healthCheckErr: fmt.Errorf("health check failed"),
			wantErr:        true,
			errMsg:         "triage attempt power cycle failed - health check: health check failed",
		},
		{
			name: "empty node ID",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "",
				config: &ClusterConfig{},
			},
			wantErr: true,
			errMsg:  "invalid node ID",
		},
		{
			name: "nil config",
			args: TriageAttemptPowerCycleArgs{
				nodeID: "node1",
				config: nil,
			},
			wantErr: true,
			errMsg:  "invalid config",
		},
	}

	ts := &testsuite.WorkflowTestSuite{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := ts.NewTestWorkflowEnvironment()
			healthCheckCalls := 0
			m := &Module{
				powerResetNodeImpl: func(ctx workflow.Context, mod *Module, args *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
					if tt.powerResetErr != nil {
						return nil, tt.powerResetErr
					}
					return &PowerResetNodeResult{}, nil
				},
				healthCheckImpl: func(ctx workflow.Context, mod *Module, args *HealthCheckArgs) (*HealthCheckResult, error) {
					if tt.healthCheckErr != nil {
						return nil, tt.healthCheckErr
					}
					healthCheckCalls++
					result := "FAIL"
					if tt.healthCheckPass || (tt.passOnAttempt > 0 && healthCheckCalls >= tt.passOnAttempt) {
						result = "PASS"
					}
					return &HealthCheckResult{
						Results: &ResultsReport{
							Result: result,
						},
					}, nil
				},
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := triageAttemptPowerCycle(ctx, m, &tt.args)
				if (err != nil) != tt.wantErr {
					t.Errorf("triageAttemptPowerCycle() error = %v, wantErr %v", err, tt.wantErr)
					return nil
				}
				if err != nil && tt.errMsg != "" && err.Error() != tt.errMsg {
					t.Errorf("triageAttemptPowerCycle() error message = %v, want %v", err.Error(), tt.errMsg)
				}
				if err == nil {
					if result.Success != tt.expectedSuccess {
						t.Errorf("triageAttemptPowerCycle() Success = %v, want %v", result.Success, tt.expectedSuccess)
					}
				}
				return nil
			})
		})
	}
}
