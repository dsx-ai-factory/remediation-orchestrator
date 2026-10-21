// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// Each new test environment discards worker-local memory and decodes the actual
// Continue-As-New payload. No fixture resets the durable owner or action receipt.
func TestDpuRecoveryMultipleCheckpointRuns(t *testing.T) {
	for _, action := range []string{"restart", "firmware"} {
		t.Run(action, func(t *testing.T) {
			cfg := validConfig()
			m, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(workflowexec.NewTenantExecutor(workflowexec.ModeSingle)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Close() })
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			args := recoveryTestArgs(action)
			args.Policy.Timeout = time.Minute
			state := dpuRecoveryCheckpoint{
				Args: args, Owner: workflow.Execution{ID: "incident-owner", RunID: "claim-owner-run"},
				Started: now, IncidentStarted: now, Deadline: now.Add(time.Minute), LastReason: "no_observation",
			}
			initEnv := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			initEnv.SetStartTime(now)
			initEnv.ExecuteWorkflow(func(ctx workflow.Context) error {
				state.Result = newDpuRecoveryCheckpoint(ctx, args).Result
				state.Result.WorkflowID, state.Result.RunID = state.Owner.ID, state.Owner.RunID
				if state.Args.FirmwareRequest != nil {
					state.Args.FirmwareRequest.WorkflowID, state.Args.FirmwareRequest.RunID = state.Owner.ID, state.Owner.RunID
					state.Args.FirmwareRequest.SubmittedAt = now.Add(-time.Second)
					state.Args.FirmwareRequest.AcceptedAt = now
				}
				return nil
			})
			if err := initEnv.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			immutable := state.Args
			originalDeadline, owner := state.Deadline, state.Owner
			reads, continuations := 0, 0
			for run := 0; run < 6; run++ {
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				env.SetStartTime(now)
				env.RegisterWorkflowWithOptions(m.dpuRecoveryObserver, workflow.RegisterOptions{Name: dpuRecoveryObserverName})
				env.RegisterActivityWithOptions(func(_ context.Context, got DpuRecoveryArgs) (*DpuRecoverySample, error) {
					if !reflect.DeepEqual(got, immutable) {
						t.Errorf("immutable incident arguments changed")
					}
					reads++
					at := env.Now()
					sample := recoveryTestSample(at)
					if reads == 1 {
						sample.Dpus[0].ObservedAt = at
						if action == "restart" {
							sample.Dpus[0].State = "Down"
						} else {
							sample.Dpus[0].Pending = true
							sample.Dpus[0].PendingFirmware = true
							sample.Dpus[0].PendingRequestedAt = state.Args.FirmwareRequest.AcceptedAt
						}
					}
					// Exercise both independent budget dimensions after real polling.
					if run < 2 {
						if run == 0 {
							env.SetCurrentHistoryLength(temporalutil.HistoryEventBudget)
						} else {
							env.SetCurrentHistorySize(temporalutil.HistoryByteBudget)
						}
					}
					return sample, nil
				}, activity.RegisterOptions{Name: "nico/read_dpu_recovery"})
				env.ExecuteWorkflow(func(ctx workflow.Context) (*dpuRecoveryObservation, error) {
					workflow.GetInfo(ctx).ParentWorkflowExecution = &state.Owner
					return m.dpuRecoveryObserver(ctx, state)
				})
				var continued *workflow.ContinueAsNewError
				if errors.As(env.GetWorkflowError(), &continued) {
					if err := converter.GetDefaultDataConverter().FromPayloads(continued.Input, &state); err != nil {
						t.Fatal(err)
					}
					// JSON is also the worker-restart persistence boundary.
					encoded, err := json.Marshal(state)
					if err != nil {
						t.Fatal(err)
					}
					var reloaded dpuRecoveryCheckpoint
					if err = json.Unmarshal(encoded, &reloaded); err != nil {
						t.Fatal(err)
					}
					state = reloaded
					if state.Deadline != originalDeadline || state.Owner != owner || !reflect.DeepEqual(state.Args, immutable) {
						t.Fatal("continuation changed deadline, owner, or submission receipt")
					}
					continuations++
					now = env.Now()
					continue
				}
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var observation dpuRecoveryObservation
				if err := env.GetWorkflowResult(&observation); err != nil {
					t.Fatal(err)
				}
				if continuations != 2 || reads != 4 || !observation.Result.Recovered || observation.Outcome != dpuRecoveryRecovered {
					t.Fatalf("continuations=%d reads=%d result=%+v", continuations, reads, observation)
				}
				if err := observation.Result.ValidateOwner(owner.ID, owner.RunID, env.Now()); err != nil {
					t.Fatal(err)
				}
				return
			}
			t.Fatal("checkpoint observer did not terminate")
		})
	}
}

func TestDpuRecoveryCheckpointRejectsForeignOwnerAndExpiredDeadline(t *testing.T) {
	for _, tc := range []string{"foreign parent", "changed target", "extended deadline", "expired deadline", "oversized checkpoint", "budget without progress", "cancelled"} {
		t.Run(tc, func(t *testing.T) {
			cfg := validConfig()
			m, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(workflowexec.NewTenantExecutor(workflowexec.ModeSingle)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Close() })
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			env.RegisterActivityWithOptions(func(context.Context, DpuRecoveryArgs) (*DpuRecoverySample, error) {
				calls++
				return recoveryTestSample(env.Now()), nil
			}, activity.RegisterOptions{Name: "nico/read_dpu_recovery"})
			if tc == "budget without progress" {
				env.SetCurrentHistoryLength(temporalutil.HistoryEventBudget)
			}
			if tc == "cancelled" {
				env.RegisterDelayedCallback(env.CancelWorkflow, 1500*time.Millisecond)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (*dpuRecoveryObservation, error) {
				state := newDpuRecoveryCheckpoint(ctx, recoveryTestArgs("restart"))
				workflow.GetInfo(ctx).ParentWorkflowExecution = &state.Owner
				switch tc {
				case "foreign parent":
					workflow.GetInfo(ctx).ParentWorkflowExecution = &workflow.Execution{ID: "other", RunID: "other"}
				case "changed target":
					state.Args.HostMachineID = "other-host"
				case "extended deadline":
					state.Deadline = state.Deadline.Add(time.Hour)
				case "expired deadline":
					state.IncidentStarted = workflow.Now(ctx).Add(-time.Minute)
					state.Deadline = state.IncidentStarted.Add(state.Args.Policy.Timeout)
				case "oversized checkpoint":
					state.Result.Details = strings.Repeat("x", dpuRecoveryCheckpointByteLimit+1)
				}
				return m.dpuRecoveryObserver(ctx, state)
			})
			if tc == "foreign parent" || tc == "changed target" || tc == "extended deadline" || tc == "oversized checkpoint" || tc == "cancelled" {
				if env.GetWorkflowError() == nil {
					t.Fatal("unsafe checkpoint accepted")
				}
			} else {
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var got dpuRecoveryObservation
				if err := env.GetWorkflowResult(&got); err != nil {
					t.Fatal(err)
				}
				if got.Result.Recovered || got.Result.ValidUntil.IsZero() == false {
					t.Fatalf("unsafe evidence: %+v", got)
				}
				if tc == "expired deadline" && got.Outcome != dpuRecoveryTimeout {
					t.Fatalf("deadline outcome=%s", got.Outcome)
				}
			}
			if tc != "cancelled" && calls != 0 {
				t.Fatalf("unsafe checkpoint read count=%d", calls)
			}
		})
	}
}

func TestDpuRecoveryLegacyVersionKeepsInProcessPolling(t *testing.T) {
	cfg := validConfig()
	m, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(workflowexec.NewTenantExecutor(workflowexec.ModeSingle)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.OnGetVersion("dpu-recovery-checkpoint-child", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	reads := 0
	env.RegisterActivityWithOptions(func(context.Context, DpuRecoveryArgs) (*DpuRecoverySample, error) {
		reads++
		sample := recoveryTestSample(env.Now())
		if reads == 1 {
			sample.Dpus[0].State = "Down"
		}
		return sample, nil
	}, activity.RegisterOptions{Name: "nico/read_dpu_recovery"})
	// No child is registered: recorded parent histories must not schedule one.
	env.ExecuteWorkflow(func(ctx workflow.Context) (*dpurecovery.Result, error) {
		if err := workflow.Sleep(ctx, 5*time.Second); err != nil {
			return nil, err
		}
		return m.waitForDpuRecovery(ctx, recoveryTestArgs("restart"))
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var got dpurecovery.Result
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatal(err)
	}
	if !got.Recovered || reads != 4 {
		t.Fatalf("legacy observation=%+v reads=%d", got, reads)
	}
}

func TestDpuRecoveryChildRefusesMissingMultitenantIdentity(t *testing.T) {
	cfg := validConfig()
	m, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(workflowexec.NewTenantExecutor(workflowexec.ModeMulti)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) (*dpurecovery.Result, error) {
		return m.waitForDpuRecovery(ctx, recoveryTestArgs("restart"))
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "tenant ID and UUID are required") {
		t.Fatalf("missing tenant identity was not rejected: %v", err)
	}
}

func TestDpuRecoveryChildErrorsPreserveAlertOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		childErr error
		outcome  dpuRecoveryOutcome
	}{
		{"child failure", temporal.NewNonRetryableApplicationError("observer failed", "fixture", nil), dpuRecoveryEscalated},
		{"watchdog timeout", temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil), dpuRecoveryTimeout},
		{"child cancellation", temporal.NewCanceledError(), dpuRecoveryCancelled},
		{"empty child result", nil, dpuRecoveryEscalated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			m, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(workflowexec.NewTenantExecutor(workflowexec.ModeSingle)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Close() })
			reader, meter := dpuMetricReader(t)
			suite := &testsuite.WorkflowTestSuite{}
			suite.SetMetricsHandler(opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{Meter: meter}))
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterWorkflowWithOptions(func(workflow.Context, dpuRecoveryCheckpoint) (*dpuRecoveryObservation, error) {
				return nil, tc.childErr
			}, workflow.RegisterOptions{Name: dpuRecoveryObserverName})
			env.ExecuteWorkflow(func(ctx workflow.Context) (*dpurecovery.Result, error) {
				return m.waitForDpuRecovery(ctx, recoveryTestArgs("restart"))
			})
			if env.GetWorkflowError() == nil {
				t.Fatal("child failure was hidden")
			}
			assertDpuCounter(t, reader, "maestro_nico_dpu_recovery_results_total", map[string]string{"action": "restart", "outcome": string(tc.outcome)})
			assertDpuRecoveryTimer(t, reader, string(tc.outcome))
		})
	}
}
