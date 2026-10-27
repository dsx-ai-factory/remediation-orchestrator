// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestHostBootRecoveryCallbackArguments(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"wait", "ensure", "enhanced"} {
		route := route
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(workflow.DefaultVersion)
			config := &ClusterConfig{}
			m := &Module{}
			calls := map[string]int{}
			check := func(ctx workflow.Context, got *Module, c *ClusterConfig, n NodeID) {
				if ctx == nil || got != m || c != config || n != "selected-node" {
					t.Errorf("callback lost context/module/config/node: %v %p %p %q", ctx, got, c, n)
				}
			}
			m.getPostCodeImpl = func(ctx workflow.Context, got *Module, a *GetPostCodeArgs) (*GetPostCodeResult, error) {
				check(ctx, got, a.config, a.nodeID)
				calls["post"]++
				return &GetPostCodeResult{PostCode: "ready"}, nil
			}
			m.waitBootImpl = func(ctx workflow.Context, got *Module, a *WaitBootArgs) (*WaitBootResult, error) {
				check(ctx, got, a.config, a.nodeID)
				calls["boot"]++
				if a.maxPolls != 7 || a.pollInterval != 2*time.Second || a.targetPost != "ready" {
					t.Errorf("boot args=%+v", a)
				}
				return &WaitBootResult{Booted: calls["boot"] == 2, PostCode: "ready"}, nil
			}
			m.getPowerStateImpl = func(ctx workflow.Context, got *Module, a *GetPowerStateArgs) (*GetPowerStateResult, error) {
				check(ctx, got, a.config, a.nodeID)
				calls["read"]++
				state := "On"
				if calls["read"] == 2 {
					state = "Off"
				}
				return &GetPowerStateResult{State: state}, nil
			}
			m.setPowerStateImpl = func(ctx workflow.Context, got *Module, a *SetPowerStateArgs) (*SetPowerStateResult, error) {
				check(ctx, got, a.config, a.nodeID)
				calls["set"]++
				want := "ForceRestart"
				if route == "enhanced" {
					want = "ForceOff"
					if calls["set"] == 2 {
						want = "On"
					}
				}
				if a.State != want {
					t.Errorf("set state=%s want=%s", a.State, want)
				}
				return &SetPowerStateResult{StateSet: false}, nil
			}
			m.waitForLoginImpl = func(ctx workflow.Context, got *Module, a *WaitForLoginArgs) (*WaitForLoginResult, error) {
				check(ctx, got, a.config, a.nodeID)
				calls["login"]++
				if a.maxAttempts != 0 || a.pollInterval != 0 {
					t.Errorf("legacy defaults changed: %+v", a)
				}
				return &WaitForLoginResult{LoginAvailable: true, Attempts: 7}, nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				switch route {
				case "wait":
					r, e := waitBootImpl(ctx, m, &WaitBootArgs{config: config, nodeID: "selected-node", targetPost: "ready", pollInterval: 2 * time.Second, maxPolls: 7})
					if e != nil || r == nil || !r.Booted {
						return fmt.Errorf("wait=%+v %v", r, e)
					}
				case "ensure":
					r, e := ensureBootImpl(ctx, m, &EnsureBootArgs{config: config, nodeID: "selected-node", targetPost: "ready", pollInterval: 2 * time.Second, maxPolls: 7, maxRetries: 2})
					if e != nil || r == nil || !r.Booted || r.Attempts != 2 {
						return fmt.Errorf("ensure=%+v %v", r, e)
					}
				case "enhanced":
					r, e := enhancedPowerCycleImpl(ctx, m, &EnhancedPowerCycleArgs{config: config, nodeID: "selected-node", waitForLogin: true})
					if e != nil || r == nil || r.Outcome != OutcomeNodeOnline {
						return fmt.Errorf("enhanced=%+v %v", r, e)
					}
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			want := map[string]int{"post": 1}
			if route == "ensure" {
				want = map[string]int{"boot": 2, "set": 1}
			}
			if route == "enhanced" {
				want = map[string]int{"read": 3, "set": 2, "login": 1}
			}
			if !reflect.DeepEqual(calls, want) {
				t.Errorf("calls=%v want=%v", calls, want)
			}
		})
	}
}
