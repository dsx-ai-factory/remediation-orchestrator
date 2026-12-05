// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

const (
	diagnosticBoundaryActivity = "diagnostic-boundary/execute"
	diagnosticBoundaryWorkflow = "diagnostic-boundary/workflow"
)

// These scenarios record fake diagnostic activities through a local Temporal
// server. Select this test and pass DIAGNOSTIC_BOUNDARY_RECORD=1 together with
// DIAGNOSTIC_BOUNDARY_HISTORY_DIR using Bazel --test_env, following the runner
// recorder example. GPU recording also needs RUNBOOKS_GPU_FIELD_DIAG_SOURCE;
// a synthetic path such as /opt/example/diagnostics is sufficient for the fakes.
// Replay with DIAGNOSTIC_BOUNDARY_RECORD=0 and the same configuration. Histories
// are written without
// redaction and matching files are overwritten; use a fresh writable directory.
// The suite-legacy case needs a producer selecting the DefaultVersion branches
// for diag_reset_node and field_diags_final_reset. Its name does not select those
// branches on current source. Preserve the producer revision and configuration
// when using a recording to check compatibility across revisions.
func TestDiagnosticBoundaryRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("DIAGNOSTIC_BOUNDARY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set DIAGNOSTIC_BOUNDARY_HISTORY_DIR to record or replay history fixtures")
	}
	record := os.Getenv("DIAGNOSTIC_BOUNDARY_RECORD") == "1"
	scenarios := []string{"common", "gpu", "post", "suite", "suite-first-fail", "suite-last-fail", "suite-legacy"}
	var tc client.Client
	if record {
		server, err := temporaltest.StartServer(t.Context(), slogt.New(t), temporaltest.WithFastScheduling())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(server.Shutdown)
		tc = server.GetClient()
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			filename := filepath.Join(directory, scenario+".json")
			if record {
				taskQueue := "diagnostic-boundary-" + scenario
				w := worker.New(tc, taskQueue, worker.Options{})
				w.RegisterWorkflowWithOptions(diagnosticBoundaryReplayWorkflow(t, scenario, nil), workflow.RegisterOptions{Name: diagnosticBoundaryWorkflow})
				w.RegisterActivityWithOptions(diagnosticBoundaryCommandActivity, activity.RegisterOptions{Name: diagnosticBoundaryActivity})
				if err := w.Start(); err != nil {
					t.Fatal(err)
				}
				defer w.Stop()
				run, runErr := tc.ExecuteWorkflow(t.Context(), client.StartWorkflowOptions{ID: taskQueue, TaskQueue: taskQueue}, diagnosticBoundaryWorkflow)
				if runErr != nil {
					t.Fatal(runErr)
				}
				if err := run.Get(t.Context(), nil); err != nil {
					t.Fatal(err)
				}
				history := &historypb.History{}
				iterator := tc.GetWorkflowHistory(t.Context(), run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
				for iterator.HasNext() {
					event, err := iterator.Next()
					if err != nil {
						t.Fatal(err)
					}
					history.Events = append(history.Events, event)
				}
				data, err := protojson.Marshal(history)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filename, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			data, err := os.ReadFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			history := &historypb.History{}
			if err := protojson.Unmarshal(data, history); err != nil {
				t.Fatal(err)
			}
			var expected []command.ExecuteCommandArgs
			for _, event := range history.Events {
				attributes := event.GetActivityTaskScheduledEventAttributes()
				if attributes == nil || attributes.GetActivityType().GetName() != diagnosticBoundaryActivity {
					continue
				}
				var invocation command.ExecuteCommandArgs
				var label string
				if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Input, &invocation, &label); err != nil {
					t.Fatal(err)
				}
				expected = append(expected, invocation)
			}
			if len(expected) == 0 {
				t.Fatal("history has no diagnostic commands")
			}
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(diagnosticBoundaryReplayWorkflow(t, scenario, expected), workflow.RegisterOptions{Name: diagnosticBoundaryWorkflow})
			started := history.Events[0].GetWorkflowExecutionStartedEventAttributes()
			if err := replayer.ReplayWorkflowHistoryWithOptions(temporallog.NewStructuredLogger(slogt.New(t)), history, worker.ReplayWorkflowHistoryOptions{OriginalExecution: workflow.Execution{ID: started.GetWorkflowId(), RunID: started.GetOriginalExecutionRunId()}}); err != nil {
				t.Fatal(err)
			}
			t.Logf("replayed %s: %d commands, %d events", scenario, len(expected), len(history.Events))
		})
	}
}

type diagnosticBoundaryReplayExecutor struct {
	*commandtest.MockCommandExecutor
	scenario string
	expected []command.ExecuteCommandArgs
	calls    int
}

func (e *diagnosticBoundaryReplayExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if e.expected != nil && (e.calls >= len(e.expected) || !reflect.DeepEqual(args, e.expected[e.calls])) {
		return nil, fmt.Errorf("diagnostic command %d differs from parent", e.calls)
	}
	e.calls++
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1}})
	var result command.ExecuteCommandResult
	err := workflow.ExecuteActivity(ctx, diagnosticBoundaryActivity, args, e.scenario).Get(ctx, &result)
	return &result, err
}

func (e *diagnosticBoundaryReplayExecutor) UploadDirectory(ctx workflow.Context, args filetransfer.UploadDirectoryArgs) error {
	_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: args.NodeID, Command: "synthetic-upload", Args: []string{args.Directory, args.Prefix, fmt.Sprint(args.ClearAfterSuccess)}})
	return err
}

func diagnosticBoundaryReplayWorkflow(t testing.TB, scenario string, expected []command.ExecuteCommandArgs) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &diagnosticBoundaryReplayExecutor{MockCommandExecutor: commandtest.NewMockCommandExecutor(t, nil), scenario: scenario, expected: expected}
		m := &Module{gpuFieldDiagSource: os.Getenv("RUNBOOKS_GPU_FIELD_DIAG_SOURCE"), command: e, filetransfer: e, nodeRegistry: &noderegistry.MockNodeRegistry{Nodes: []*noderegistry.DatacenterNode{{Hostname: "node.example.test", DatacenterNodeID: "node-1"}}}}
		m.createDirectoryImpl = func(ctx workflow.Context, _ *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(args.nodeID), Command: "mkdir", Args: []string{args.dirPath}})
			return &CreateDirectoryResult{}, err
		}
		m.getControlHostImpl = func(workflow.Context, *Module, *getControlHostArgs) (*getControlHostResult, error) {
			return &getControlHostResult{node: &noderegistry.DatacenterNode{DatacenterNodeID: "control-1"}}, nil
		}
		m.powerCycleNodeImpl = func(ctx workflow.Context, _ *Module, _ *PowerCycleNodeArgs) (*PowerCycleNodeResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{Command: "synthetic-reset"})
			return &PowerCycleNodeResult{Success: true}, err
		}
		m.powerResetNodeImpl = func(ctx workflow.Context, _ *Module, _ *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{Command: "synthetic-power-reset"})
			return &PowerResetNodeResult{Success: true}, err
		}
		stage := func(ctx workflow.Context, label string) (*report.Report, error) {
			_, err := e.ExecuteCommand(ctx, command.ExecuteCommandArgs{Command: "synthetic-stage", Args: []string{label}})
			result := "PASS"
			if scenario == "suite-"+label+"-fail" {
				result = "FAIL"
			}
			return report.NewReport(report.Report{Result: result}), err
		}
		m.fieldDiagsIstImpl = func(ctx workflow.Context, _ *Module, _ *fieldDiagsIstArgs) (*fieldDiagsIstResult, error) {
			r, err := stage(ctx, "first")
			return &fieldDiagsIstResult{Results: r}, err
		}
		m.fieldDiagsHgxImpl = func(ctx workflow.Context, _ *Module, _ *fieldDiagsHgxArgs) (*fieldDiagsHgxResult, error) {
			r, err := stage(ctx, "second")
			return &fieldDiagsHgxResult{Results: r}, err
		}
		m.fieldDiagsGpuImpl = func(ctx workflow.Context, _ *Module, _ *fieldDiagsGpuArgs) (*fieldDiagsGpuResult, error) {
			r, err := stage(ctx, "last")
			return &fieldDiagsGpuResult{Results: r}, err
		}
		config := &ClusterConfig{FieldiagSrc: "/operator/diagnostic", BmcNetwork: "example.test", BmcRedfishUser: "operator"}
		var err error
		switch scenario {
		case "common":
			ctx, _ = withTestID(ctx, "diagnostic-boundary")
			var result *report.Report
			result, err = runCommonFieldDiagnostics(ctx, m, &fieldDiagsArgs{config: config, nodeID: "node-1"}, "--operator-test", "synthetic")
			if err == nil && result.Result != "PASS" {
				return fmt.Errorf("common verdict changed")
			}
		case "gpu":
			ctx, _ = withTestID(ctx, "diagnostic-boundary")
			var result *fieldDiagsGpuResult
			result, err = fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{config: config, nodeID: "node-1"})
			if err == nil && result.Results.Result != "PASS" {
				return fmt.Errorf("GPU verdict changed")
			}
		case "post":
			var result *GetPostCodeResult
			result, err = getPostCodeImpl(ctx, m, &GetPostCodeArgs{config: config, nodeID: "node-1"})
			if err == nil && result.PostCode != "ab" {
				return fmt.Errorf("POST normalization changed")
			}
		default:
			var result *TestSuiteFieldDiagsResult
			result, err = testSuiteFieldDiags(ctx, m, &TestSuiteFieldDiagsArgs{config: config, nodeID: "node-1", failFast: true})
			if err == nil && result.Healthy != (scenario == "suite" || scenario == "suite-legacy") {
				return fmt.Errorf("suite verdict changed")
			}
		}
		if err != nil {
			return err
		}
		if expected != nil && e.calls != len(expected) {
			return fmt.Errorf("commands=%d, parent=%d", e.calls, len(expected))
		}
		return nil
	}
}

func diagnosticBoundaryCommandActivity(_ context.Context, args command.ExecuteCommandArgs, scenario string) (*command.ExecuteCommandResult, error) {
	result := &command.ExecuteCommandResult{}
	if strings.Contains(args.Command, "grep -qi") {
		result.Stdout = "0"
	}
	if scenario == "post" {
		result.Stdout = " Ab \n"
	}
	return result, nil
}
