// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

func TestPublicBMCPowerProbeAndStateMatrix(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"get", "set", "offline", "online"} {
		for _, response := range []string{"on", "off", "unknown", "nil", "exit", "error"} {
			t.Run(op+"/"+response, func(t *testing.T) {
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				calls := 0
				var timers []time.Duration
				env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers = append(timers, d) })
				e := &bmcPowerExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					calls++
					want := command.ExecuteCommandArgs{NodeID: "control-1", Command: "operator-probe", Args: []string{op}}
					if !reflect.DeepEqual(a, want) {
						t.Errorf("invocation=%+v want=%+v", a, want)
					}
					switch response {
					case "nil":
						return nil, nil
					case "exit":
						return &command.ExecuteCommandResult{ExitCode: 7, Stderr: "denied"}, nil
					case "error":
						return nil, errors.New("transport")
					case "on":
						return &command.ExecuteCommandResult{Stdout: "Chassis Power is ON"}, nil
					case "off":
						return &command.ExecuteCommandResult{Stdout: "Chassis Power is off"}, nil
					default:
						return &command.ExecuteCommandResult{Stdout: "other"}, nil
					}
				}}
				invocation := command.ExecuteCommandArgs{NodeID: "control-1", Command: "operator-probe", Args: []string{op}}
				env.ExecuteWorkflow(func(ctx workflow.Context) error {
					var result any
					var err error
					wantErr := ""
					var want any
					bad := response == "nil" || response == "exit" || response == "error"
					switch op {
					case "get":
						result, err = ReadPowerState(ctx, e, invocation)
						state := map[string]string{"on": "On", "off": "Off", "unknown": "Unknown"}[response]
						want = &GetPowerStateResult{State: state}
						if bad {
							want = (*GetPowerStateResult)(nil)
							wantErr = map[string]string{"nil": "power status command returned nil result", "exit": "chassis power status failed with exit code 7: denied", "error": "failed to execute power status command: transport"}[response]
						}
					case "set":
						err = ChangePowerState(ctx, e, invocation, "soft")
						result = publicBMCResult(err == nil, err)
						want = publicBMCResult(true, nil)
						if bad {
							want = (*bool)(nil)
							wantErr = map[string]string{"nil": "power soft command returned nil result", "exit": "chassis power soft failed with exit code 7: denied", "error": "failed to execute power soft command: transport"}[response]
						}
					case "offline":
						result = VerifyBMCOffline(ctx, e, invocation)
						want = bad
					case "online":
						result, err = VerifyBMCOnline(ctx, e, func() command.ExecuteCommandArgs { return invocation }, time.Second, 2)
						want = !bad
					}
					gotErr := ""
					if err != nil {
						gotErr = err.Error()
					}
					if gotErr != wantErr || !reflect.DeepEqual(result, want) {
						t.Errorf("got %v/%q want %v/%q", result, gotErr, want, wantErr)
					}
					return nil
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				expected := 1
				if op == "online" && (response == "nil" || response == "exit" || response == "error") {
					expected = 2
					if !reflect.DeepEqual(timers, []time.Duration{time.Second, time.Second}) {
						t.Errorf("final poll sleep lost: %v", timers)
					}
				}
				if calls != expected {
					t.Errorf("calls=%d want %d", calls, expected)
				}
			})
		}
	}
}
