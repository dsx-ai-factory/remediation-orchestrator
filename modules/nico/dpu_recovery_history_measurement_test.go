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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	sdkworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"go.temporal.io/server/common/dynamicconfig"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// Server-reported sizes include persistence overhead; measuring JSON output
// alone would underestimate the headroom required to finish a Temporal run.
func TestDpuRecoveryHistoryHeadroom(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, action                       string
		large, readFailure, explicitBudget bool
	}{
		{name: "restart", action: "restart"},
		{name: "firmware", action: "firmware"},
		{name: "restart_read_failure", action: "restart", readFailure: true},
		{name: "firmware_max_payloads", action: "firmware", large: true},
		{name: "firmware_explicit_byte_budget", action: "firmware", large: true, explicitBudget: true},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			server, err := temporaltest.StartServer(ctx, slogt.New(t), temporaltest.WithFastScheduling(), func(d dynamicconfig.StaticClient) {
				// Low server recommendations make several real continuations observable
				// without thousands of one-second polls. Large inputs exercise bytes.
				if tc.explicitBudget {
					d[dynamicconfig.HistoryCountSuggestContinueAsNew.Key()] = 50 * 1024
					d[dynamicconfig.HistorySizeSuggestContinueAsNew.Key()] = 50 * 1024 * 1024
				} else if tc.large {
					d[dynamicconfig.HistoryCountSuggestContinueAsNew.Key()] = 4096
					d[dynamicconfig.HistorySizeSuggestContinueAsNew.Key()] = 1024 * 1024
				} else {
					d[dynamicconfig.HistoryCountSuggestContinueAsNew.Key()] = 20
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(server.Shutdown)
			client := server.GetClient()
			cfg := validConfig()
			executor := workflowexec.NewTenantExecutor(workflowexec.ModeSingle)
			mod, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithTenantWorkflowExecutor(executor))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = mod.Close() })
			var reads atomic.Int32
			parent := func(ctx workflow.Context) (*dpuRecoveryObservation, error) {
				args := recoveryTestArgs(tc.action)
				args.Policy.Timeout = 40 * time.Second
				args.Policy.StableFor = 4 * time.Second
				if tc.explicitBudget {
					args.Policy.StableFor = 18 * time.Second
				}
				args.Policy.MaxHealthAge = 5 * time.Second
				if tc.large {
					args.DpuMachineIDs = nil
					for i := 0; i < 16; i++ {
						args.DpuMachineIDs = append(args.DpuMachineIDs, fmt.Sprintf("dpu-%d", i))
					}
					args.FirmwareRequest.DpuMachineID = args.DpuMachineIDs[0]
					// A large but valid policy reference drives activity inputs near 64 KiB.
					encoded, encodeErr := json.Marshal(args)
					if encodeErr != nil {
						return nil, encodeErr
					}
					args.Policy.ContractReference += strings.Repeat("x", dpuRecoveryArgsByteLimit-1024-len(encoded))
				}
				state := newDpuRecoveryCheckpoint(ctx, args)
				if state.Args.FirmwareRequest != nil {
					receipt := state.Args.FirmwareRequest
					receipt.WorkflowID, receipt.RunID = state.Owner.ID, state.Owner.RunID
					receipt.SubmittedAt, receipt.AcceptedAt = state.Started, state.Started
				}
				if tc.large {
					// Validate the maximum accepted checkpoint contract independently of
					// today's small diagnostic strings. Leave 16 KiB for progress maps.
					encoded, encodeErr := json.Marshal(state)
					if encodeErr != nil {
						return nil, encodeErr
					}
					state.Result.Reason = strings.Repeat("x", dpuRecoveryCheckpointByteLimit-16*1024-len(encoded))
				}
				future, startErr := executor.ExecuteChild(ctx, workflowexec.TenantChildRequest{ID: workflowexec.AutoID()}, dpuRecoveryObserverName, state)
				if startErr != nil {
					return nil, startErr
				}
				var result dpuRecoveryObservation
				if getErr := future.Get(ctx, &result); getErr != nil {
					return nil, getErr
				}
				return &result, nil
			}
			w := sdkworker.New(client, "history-measurement", sdkworker.Options{})
			w.RegisterWorkflow(parent)
			w.RegisterWorkflowWithOptions(mod.dpuRecoveryObserver, workflow.RegisterOptions{Name: dpuRecoveryObserverName})
			w.RegisterActivityWithOptions(func(_ context.Context, args DpuRecoveryArgs) (*DpuRecoverySample, error) {
				n := reads.Add(1)
				if tc.readFailure && n == 4 {
					return nil, fmt.Errorf("simulated transient NICo read failure")
				}
				sample := recoveryTestSample(time.Now().UTC())
				sample.Dpus = nil
				for _, id := range args.DpuMachineIDs {
					dpu := recoveryTestSample(time.Now().UTC()).Dpus[0]
					dpu.ID = id
					if n == 1 {
						if tc.action == "restart" {
							dpu.State = "Down"
						} else {
							dpu.Pending, dpu.PendingFirmware = true, true
							dpu.PendingRequestedAt = args.FirmwareRequest.AcceptedAt
						}
					}
					sample.Dpus = append(sample.Dpus, dpu)
				}
				if tc.large {
					encoded, encodeErr := json.Marshal(sample)
					if encodeErr != nil {
						return nil, encodeErr
					}
					sample.Dpus[0].HealthReports[0].TriggeredBy = strings.Repeat("x", dpuRecoverySampleByteLimit-1024-len(encoded))
				}
				encoded, encodeErr := json.Marshal(sample)
				if encodeErr != nil || len(encoded) > dpuRecoverySampleByteLimit {
					return nil, fmt.Errorf("invalid bounded measurement sample")
				}
				return sample, nil
			}, activity.RegisterOptions{Name: "nico/read_dpu_recovery"})
			if err = w.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(w.Stop)
			run, err := client.ExecuteWorkflow(ctx, temporalclient.StartWorkflowOptions{ID: "history-measurement", TaskQueue: "history-measurement"}, parent)
			if err != nil {
				t.Fatal(err)
			}
			var result dpuRecoveryObservation
			if err = run.Get(ctx, &result); err != nil {
				t.Fatal(err)
			}
			if result.Result == nil || !result.Result.Recovered {
				t.Fatalf("recovery failed: %+v", result.Result)
			}
			events := readRecoveryMeasurementHistory(t, ctx, client, run.GetID(), run.GetRunID())
			childID, childRun := "", ""
			for _, event := range events {
				if child := event.GetChildWorkflowExecutionStartedEventAttributes(); child != nil {
					childID, childRun = child.GetWorkflowExecution().GetWorkflowId(), child.GetWorkflowExecution().GetRunId()
				}
			}
			if childID == "" {
				t.Fatal("missing recovery child")
			}
			var measured recoveryHistoryMeasurement
			continuations := 0
			for childRun != "" {
				history := readRecoveryMeasurementHistory(t, ctx, client, childID, childRun)
				description, describeErr := client.DescribeWorkflowExecution(ctx, childID, childRun)
				if describeErr != nil {
					t.Fatal(describeErr)
				}
				measured.measure(t, history, description.WorkflowExecutionInfo.GetHistorySizeBytes())
				if len(history) > temporalutil.HistoryEventBudget || description.WorkflowExecutionInfo.GetHistorySizeBytes() > temporalutil.HistoryByteBudget {
					t.Fatal("completed observer run exceeded the application budget")
				}
				childRun = ""
				for _, event := range history {
					if continued := event.GetWorkflowExecutionContinuedAsNewEventAttributes(); continued != nil {
						childRun = continued.GetNewExecutionRunId()
						continuations++
					}
				}
			}
			if continuations < 2 {
				t.Fatalf("continuations=%d; want at least two", continuations)
			}
			// Reserve one entire polling cycle even though rollover occurs between
			// completed reads, then the close/checkpoint overhead, with margin.
			if measured.PollEvents+measured.CloseEvents >= temporalutil.HistoryEventReserve || measured.PollBytes+measured.CloseBytes >= temporalutil.HistoryByteReserve {
				t.Fatalf("poll plus close exceeded reserved headroom: %+v", measured)
			}
			if tc.readFailure && measured.FailureCheckpoints == 0 {
				t.Fatal("transient read failure was not carried through a checkpoint")
			}
			if tc.large && (measured.InputBytes < 60*1024 || measured.SampleBytes < 250*1024 || measured.CheckpointBytes < 480*1024) {
				t.Fatalf("maximum-payload fixture no longer exercises size limits: %+v", measured)
			}
			// Persist numeric evidence as a Bazel artifact because the repository's
			// test wrapper hides logs from successful tests.
			if output := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR"); output != "" {
				report := struct {
					Action        string
					Continuations int
					Reads         int32
					Measurement   recoveryHistoryMeasurement
				}{tc.action, continuations, reads.Load(), measured}
				encoded, encodeErr := json.MarshalIndent(report, "", "  ")
				if encodeErr != nil {
					t.Fatal(encodeErr)
				}
				if writeErr := os.WriteFile(filepath.Join(output, tc.name+"-history.json"), encoded, 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
			}

			t.Logf("history evidence: action=%s continuations=%d reads=%d measured=%+v", tc.action, continuations, reads.Load(), measured)
		})
	}
}

type recoveryHistoryMeasurement struct {
	FailureCheckpoints                             int
	PollEvents, CloseEvents, PollBytes, CloseBytes int64
	InputBytes, SampleBytes, CheckpointBytes       int
}

func (m *recoveryHistoryMeasurement) measure(t *testing.T, events []*historypb.HistoryEvent, finalBytes int64) {
	t.Helper()
	var lastPollEvent, lastPollBytes, lastTaskEvent, lastTaskBytes, suggestEvent, suggestBytes int64
	for _, event := range events {
		if started := event.GetWorkflowTaskStartedEventAttributes(); started != nil {
			lastTaskEvent, lastTaskBytes = event.GetEventId(), started.GetHistorySizeBytes()
			if suggestEvent == 0 && started.GetSuggestContinueAsNew() {
				suggestEvent, suggestBytes = event.GetEventId(), lastTaskBytes
			}
		}
		if scheduled := event.GetActivityTaskScheduledEventAttributes(); scheduled != nil {
			m.InputBytes = max(m.InputBytes, proto.Size(scheduled.GetInput()))
			if lastPollEvent != 0 {
				m.PollEvents = max(m.PollEvents, event.GetEventId()-lastPollEvent)
				m.PollBytes = max(m.PollBytes, lastTaskBytes-lastPollBytes)
			}
			lastPollEvent, lastPollBytes = event.GetEventId(), lastTaskBytes
		}
		if completed := event.GetActivityTaskCompletedEventAttributes(); completed != nil {
			m.SampleBytes = max(m.SampleBytes, proto.Size(completed.GetResult()))
		}
		if continued := event.GetWorkflowExecutionContinuedAsNewEventAttributes(); continued != nil {
			if suggestEvent == 0 {
				if lastTaskEvent < temporalutil.HistoryEventBudget-temporalutil.HistoryEventReserve && lastTaskBytes < temporalutil.HistoryByteBudget-temporalutil.HistoryByteReserve {
					t.Fatal("measurement run continued without reaching either trigger")
				}
				suggestEvent, suggestBytes = lastTaskEvent, lastTaskBytes
			}
			m.CloseEvents = max(m.CloseEvents, event.GetEventId()-suggestEvent)
			m.CloseBytes = max(m.CloseBytes, finalBytes-suggestBytes)
			m.CheckpointBytes = max(m.CheckpointBytes, proto.Size(continued.GetInput()))
			var checkpoint dpuRecoveryCheckpoint
			if err := converter.GetDefaultDataConverter().FromPayloads(continued.GetInput(), &checkpoint); err != nil {
				t.Fatal(err)
			}
			if checkpoint.Failures > 0 {
				m.FailureCheckpoints++
			}
			if checkpoint.Result.Recovered || checkpoint.Deadline.Sub(checkpoint.IncidentStarted) != checkpoint.Args.Policy.Timeout {
				t.Fatal("measured continuation changed recovery state or deadline")
			}
		}
	}
}

func readRecoveryMeasurementHistory(t *testing.T, ctx context.Context, client temporalclient.Client, id, run string) []*historypb.HistoryEvent {
	t.Helper()
	iterator := client.GetWorkflowHistory(ctx, id, run, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	var events []*historypb.HistoryEvent
	for iterator.HasNext() {
		event, err := iterator.Next()
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}
