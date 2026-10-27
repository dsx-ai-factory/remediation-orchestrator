// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestHostHealthTriageCallbackTiming(t *testing.T) {
	t.Parallel()
	t.Run("reset changes callback node and interval before health", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		args := &TriageAttemptPowerCycleArgs{config: &ClusterConfig{RebootPollInterval: "1s"}, nodeID: "reset-node"}
		var nodes []string
		var timers []time.Duration
		m := &Module{}
		m.healthCheckImpl = func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
			return nil, fmt.Errorf("stale callback")
		}
		m.powerResetNodeImpl = func(_ workflow.Context, _ *Module, a *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
			nodes = append(nodes, string(a.nodeID))
			args.nodeID = "health-first"
			args.config = &ClusterConfig{RebootPollInterval: "3s"}
			m.healthCheckImpl = func(_ workflow.Context, _ *Module, a *HealthCheckArgs) (*HealthCheckResult, error) {
				nodes = append(nodes, string(a.nodeID))
				args.config.RebootPollInterval = "9s"
				return nil, nil
			}
			return &PowerResetNodeResult{Success: false}, nil
		}
		env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers = append(timers, d) })
		env.SetOnTimerFiredListener(func(string) {
			args.nodeID = "health-after-timer"
			args.config = &ClusterConfig{HealthCheckScriptPath: "/after-timer"}
			m.healthCheckImpl = func(_ workflow.Context, _ *Module, a *HealthCheckArgs) (*HealthCheckResult, error) {
				nodes = append(nodes, string(a.nodeID))
				if a.config != args.config || a.config.HealthCheckScriptPath != "/after-timer" {
					t.Error("stale health config")
				}
				return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
			}
		})
		env.ExecuteWorkflow(func(ctx workflow.Context) (*TriageAttemptPowerCycleResult, error) {
			return triageAttemptPowerCycle(ctx, m, args)
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		var got TriageAttemptPowerCycleResult
		if err := env.GetWorkflowResult(&got); err != nil {
			t.Fatal(err)
		}
		if !got.Success || !reflect.DeepEqual(nodes, []string{"reset-node", "health-first", "health-after-timer"}) || !reflect.DeepEqual(timers, []time.Duration{3 * time.Second}) {
			t.Fatalf("result=%+v nodes=%v timers=%v", got, nodes, timers)
		}
	})
	for _, route := range []string{"bmc", "health repair"} {
		route := route
		t.Run(route+" refreshes health after reset", func(t *testing.T) {
			t.Parallel()
			config := &ClusterConfig{}
			m := &Module{}
			var nodes []string
			initial := func(_ workflow.Context, _ *Module, a *HealthCheckArgs) (*HealthCheckResult, error) {
				nodes = append(nodes, string(a.nodeID))
				return nil, nil
			}
			changed := func(_ workflow.Context, _ *Module, a *HealthCheckArgs) (*HealthCheckResult, error) {
				nodes = append(nodes, string(a.nodeID))
				return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
			}
			m.healthCheckImpl = initial
			if route == "bmc" {
				args := &TriageBmcResetArgs{config: config, nodeID: "before"}
				m.bmcResetImpl = func(workflow.Context, *Module, *BmcResetArgs) (*BmcResetResult, error) {
					args.nodeID = "after"
					m.healthCheckImpl = changed
					return nil, nil
				}
				got, err := executeTriageWorkflow(t, func(ctx workflow.Context) (*TriageBmcResetResult, error) {
					return triageBmcResetProdRunbook(ctx, m, args)
				})
				if err != nil || got == nil || !got.Success || !reflect.DeepEqual(nodes, []string{"after"}) {
					t.Fatalf("result=%+v nodes=%v err=%v", got, nodes, err)
				}
			} else {
				args := &TriageAttemptHealthcheckArgs{config: config, nodeID: "before"}
				m.powerResetNodeImpl = func(workflow.Context, *Module, *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
					args.nodeID = "after"
					m.healthCheckImpl = changed
					return &PowerResetNodeResult{Success: true}, nil
				}
				got, err := executeTriageWorkflow(t, func(ctx workflow.Context) (*TriageAttemptHealthcheckResult, error) {
					return triageAttemptHealthcheckProdRunbook(ctx, m, args)
				})
				if err != nil || got == nil || !got.Success || !reflect.DeepEqual(nodes, []string{"before", "after"}) {
					t.Fatalf("result=%+v nodes=%v err=%v", got, nodes, err)
				}
			}
		})
	}
}

func TestHostHealthTriageSettleBoundary(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{workflow.DefaultVersion, 1} {
		for _, successAt := range []int{0, 1, 2, 4} {
			version := version
			successAt := successAt
			t.Run(fmt.Sprintf("version=%d/success=%d", version, successAt), func(t *testing.T) {
				t.Parallel()
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				env.OnGetVersion("triage_power_cycle_settle_retries", workflow.DefaultVersion, workflow.Version(1)).Return(version)
				checks := 0
				var timers []time.Duration
				env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers = append(timers, d) })
				m := &Module{powerResetNodeImpl: func(workflow.Context, *Module, *PowerResetNodeArgs) (*PowerResetNodeResult, error) { return nil, nil }, healthCheckImpl: func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
					checks++
					if checks == successAt {
						return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
					}
					return nil, nil
				}}
				env.ExecuteWorkflow(func(ctx workflow.Context) (*TriageAttemptPowerCycleResult, error) {
					return triageAttemptPowerCycle(ctx, m, &TriageAttemptPowerCycleArgs{config: &ClusterConfig{RebootPollInterval: "2s"}, nodeID: "node-1"})
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var got TriageAttemptPowerCycleResult
				if err := env.GetWorkflowResult(&got); err != nil {
					t.Fatal(err)
				}
				wantChecks := 4
				if version == workflow.DefaultVersion {
					wantChecks = 1
				}
				if successAt > 0 && successAt < wantChecks {
					wantChecks = successAt
				}
				success := successAt > 0 && successAt <= wantChecks
				if checks != wantChecks || len(timers) != wantChecks-1 || got.Success != success {
					t.Fatalf("checks=%d timers=%v result=%+v", checks, timers, got)
				}
				for _, d := range timers {
					if d != 2*time.Second {
						t.Fatalf("timer=%s", d)
					}
				}
			})
		}
	}
	t.Run("cancel retry sleep", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		var cancel workflow.CancelFunc
		env.SetOnTimerScheduledListener(func(string, time.Duration) { cancel() })
		checks := 0
		m := &Module{powerResetNodeImpl: func(workflow.Context, *Module, *PowerResetNodeArgs) (*PowerResetNodeResult, error) { return nil, nil }, healthCheckImpl: func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
			checks++
			return nil, nil
		}}
		var got *TriageAttemptPowerCycleResult
		var observed error
		env.ExecuteWorkflow(func(ctx workflow.Context) error {
			ctx, cancel = workflow.WithCancel(ctx)
			got, observed = triageAttemptPowerCycle(ctx, m, &TriageAttemptPowerCycleArgs{config: &ClusterConfig{}, nodeID: "node-1"})
			return nil
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		if got != nil || checks != 1 || !temporal.IsCanceledError(observed) || observed.Error() != "triage attempt power cycle failed - sleep: canceled" {
			t.Fatalf("result=%+v checks=%d err=%v", got, checks, observed)
		}
	})
}

func TestHostHealthTriageErrorIdentity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, want string }{
		{"default", "health check failed with error: sentinel"},
		{"bmc reset", "failed to reset BMC: sentinel"},
		{"bmc health", "failed to run health check after BMC reset: sentinel; RMA required"},
		{"repair initial", "initial health check failed with error: sentinel"},
		{"repair reset", "failed to power reset node: sentinel"},
		{"repair failed reset", "power reset node did not succeed"},
		{"repair second", "second health check failed with error: sentinel"},
		{"power reset", "triage attempt power cycle failed - power reset node: sentinel"},
		{"power health", "triage attempt power cycle failed - health check: sentinel"},
		{"suite", "failed to run health check: sentinel"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sentinel := errors.New("sentinel")
			checks := 0
			m := &Module{healthCheckImpl: func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
				checks++
				if tc.name == "repair reset" || tc.name == "repair failed reset" || (tc.name == "repair second" && checks == 1) {
					return nil, nil
				}
				return nil, sentinel
			}, powerResetNodeImpl: func(workflow.Context, *Module, *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
				if tc.name == "repair second" {
					return &PowerResetNodeResult{Success: true}, nil
				}
				if tc.name == "repair failed reset" {
					return &PowerResetNodeResult{}, nil
				}
				if tc.name == "power health" {
					return nil, nil
				}
				return nil, sentinel
			}, bmcResetImpl: func(workflow.Context, *Module, *BmcResetArgs) (*BmcResetResult, error) {
				if tc.name == "bmc health" {
					return nil, nil
				}
				return nil, sentinel
			}}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			c := &ClusterConfig{FeatureFlags: []string{FeatureFlagHealthcheck}}
			var observed error
			var result any
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				switch tc.name {
				case "default":
					result, observed = triageDefaultProdRunbook(ctx, m, &TriageDefaultArgs{config: c})
				case "bmc reset", "bmc health":
					result, observed = triageBmcResetProdRunbook(ctx, m, &TriageBmcResetArgs{config: c, nodeID: "node-1"})
				case "repair initial", "repair reset", "repair failed reset", "repair second":
					result, observed = triageAttemptHealthcheckProdRunbook(ctx, m, &TriageAttemptHealthcheckArgs{config: c})
				case "power reset", "power health":
					result, observed = triageAttemptPowerCycle(ctx, m, &TriageAttemptPowerCycleArgs{config: c, nodeID: "node-1"})
				case "suite":
					result, observed = testSuiteHealthValidationImpl(ctx, m, &TestSuiteHealthValidationArgs{config: c})
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			wantCause := tc.name != "repair failed reset"
			if observed == nil || observed.Error() != tc.want || errors.Is(observed, sentinel) != wantCause || !reflect.ValueOf(result).IsNil() {
				t.Fatalf("result=%+v err=%v cause=%v", result, observed, errors.Is(observed, sentinel))
			}
		})
	}
}
