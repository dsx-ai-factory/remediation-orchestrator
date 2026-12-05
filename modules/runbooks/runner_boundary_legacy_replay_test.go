// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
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
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

const runnerBoundaryLegacyWorkflow = "runner-boundary/legacy-workflow"

// These synthetic legacy-route histories use a pinned producer selecting the
// supported DefaultVersion branches listed in the marker assertions below, while
// retaining UUID version 1. Current production code replays the resulting files.
// RUNNER_BOUNDARY_LEGACY_RECORD=1 alone does not select those old branches: the
// recorder requires a corresponding producer revision or isolated producer copy.
// Do not change production version gates to make a recording pass. No legacy
// producer is bundled here; preserve its revision and preparation procedure.
// Pass RUNNER_BOUNDARY_LEGACY_HISTORY_DIR and the same synthetic resource URL as
// the runner recorder through Bazel --test_env. Use a fresh writable directory;
// recording overwrites matching files and writes payloads without redaction.
// Replay against current source with RUNNER_BOUNDARY_LEGACY_RECORD=0. These are
// synthetic compatibility checks, not histories captured from deployed workers.
func TestRunnerBoundaryLegacyRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("RUNNER_BOUNDARY_LEGACY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set RUNNER_BOUNDARY_LEGACY_HISTORY_DIR to record or replay legacy history fixtures")
	}
	record := os.Getenv("RUNNER_BOUNDARY_LEGACY_RECORD") == "1"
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
	for _, scenario := range []string{"legacy-provisioned", "legacy-acquire", "legacy-transport", "legacy-exit-one"} {
		t.Run(scenario, func(t *testing.T) {
			filename := filepath.Join(directory, scenario+".json")
			if record {
				runnerBoundaryRecordLegacy(t, tc, filename, scenario)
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
			var outcome runnerBoundaryLegacyOutcome
			completed, uuidVersion := false, false
			for _, event := range history.Events {
				if attributes := event.GetMarkerRecordedEventAttributes(); attributes.GetMarkerName() == "Version" {
					var changeID string
					var version workflow.Version
					if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Details["change-id"], &changeID); err != nil {
						t.Fatal(err)
					}
					if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Details["version"], &version); err != nil {
						t.Fatal(err)
					}
					switch changeID {
					case "atomic-download-wfrun", "wfrun_set_default_image_timeout", "wfrun_set_image_download_max_duration", "wfrun_ensure_output_path_writable", "wfrun_infra_error_retry", "wfrun_parse_results_on_exit_code_1":
						t.Fatalf("legacy oracle contains current marker %s=%d", changeID, version)
					case "uuid-generation-with-side-effect":
						if version != 1 {
							t.Fatalf("unsupported UUID version: %d", version)
						}
						uuidVersion = true
					}
				}
				if event.GetTimerStartedEventAttributes() != nil {
					t.Fatal("legacy runner unexpectedly scheduled a workflow timer")
				}
				if attributes := event.GetActivityTaskScheduledEventAttributes(); attributes.GetActivityType().GetName() == runnerBoundaryActivity {
					var invocation command.ExecuteCommandArgs
					var label string
					var invocationIndex, executionIndex int
					if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Input, &invocation, &label, &invocationIndex, &executionIndex); err != nil {
						t.Fatal(err)
					}
					expected = append(expected, invocation)
				}
				if attributes := event.GetWorkflowExecutionCompletedEventAttributes(); attributes != nil {
					if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Result, &outcome); err != nil {
						t.Fatal(err)
					}
					completed = true
				}
			}
			if !completed || !uuidVersion || len(expected) == 0 || outcome.Executions != 1 || outcome.Commands != len(expected) {
				t.Fatalf("invalid legacy oracle: completed=%v UUID=%v commands=%d outcome=%+v", completed, uuidVersion, len(expected), outcome)
			}
			switch scenario {
			case "legacy-transport":
				if !strings.Contains(outcome.Error, "synthetic transport timeout") || outcome.ReportJSON != "" || outcome.ToolOutput != "" {
					t.Fatalf("legacy transport outcome=%+v", outcome)
				}
			case "legacy-exit-one":
				if outcome.Error != "wfrun failed with error TEST_FAILURE (code 1)" || outcome.ReportJSON != "" || outcome.ToolOutput != "" {
					t.Fatalf("legacy exit-one outcome=%+v", outcome)
				}
			default:
				if outcome.Error != "" || outcome.ReportJSON == "" || outcome.ToolOutput != "raw output\n\n" {
					t.Fatalf("legacy success outcome=%+v", outcome)
				}
			}
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(runnerBoundaryLegacyReplayWorkflow(t, scenario, expected, &outcome), workflow.RegisterOptions{Name: runnerBoundaryLegacyWorkflow})
			started := history.Events[0].GetWorkflowExecutionStartedEventAttributes()
			if err := replayer.ReplayWorkflowHistoryWithOptions(temporallog.NewStructuredLogger(slogt.New(t)), history, worker.ReplayWorkflowHistoryOptions{OriginalExecution: workflow.Execution{ID: started.GetWorkflowId(), RunID: started.GetOriginalExecutionRunId()}}); err != nil {
				t.Fatal(err)
			}
			t.Logf("replayed legacy oracle %s: %d commands, %d events, no workflow timers, UUID version 1", scenario, len(expected), len(history.Events))
		})
	}
}

type runnerBoundaryLegacyOutcome struct {
	ReportJSON string
	ToolOutput string
	Error      string
	Commands   int
	Executions int
	Elapsed    time.Duration
}

func runnerBoundaryLegacyReplayWorkflow(t testing.TB, scenario string, expected []command.ExecuteCommandArgs, want *runnerBoundaryLegacyOutcome) func(workflow.Context) (runnerBoundaryLegacyOutcome, error) {
	return func(ctx workflow.Context) (runnerBoundaryLegacyOutcome, error) {
		started := workflow.Now(ctx)
		executor := &runnerBoundaryReplayExecutor{MockCommandExecutor: commandtest.NewMockCommandExecutor(t, nil), scenario: scenario, expected: expected}
		module := &Module{wfrunResourceBaseURL: os.Getenv("RUNBOOKS_WFRUN_RESOURCE_BASE_URL"), command: executor, featureFlags: featureflags.NewMockFeatureFlags(map[string]bool{"wfrun_retry_together": true}), prepareTestRunnerImpl: prepareTestRunnerProdRunbook}
		module.createDirectoryImpl = func(ctx workflow.Context, _ *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			_, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: string(args.nodeID), Command: "mkdir", Args: []string{args.dirPath}})
			return &CreateDirectoryResult{}, err
		}
		result, err := WfrunExec(ctx, module, &wfrunExecArgs{nodeID: "node-1", config: &ClusterConfig{
			WfrunArtifactName: "operator-runner", WfrunArtifactVersion: "v4.5.36", ArtifactoryUser: "operator-old", NewArtifactoryUser: "operator-new", WfrunRetryInitialDelay: "1ms",
		}, options: WfrunOptions{Image: "registry.example.test/tool:v1", Command: "diagnose", OutputPath: "/operator/results", Timeout: time.Minute}})
		outcome := runnerBoundaryLegacyOutcome{Commands: executor.calls, Executions: executor.executions, Elapsed: workflow.Now(ctx).Sub(started)}
		if err != nil {
			outcome.Error = err.Error()
		} else {
			data, marshalErr := json.Marshal(result.resultsReport)
			if marshalErr != nil {
				return outcome, marshalErr
			}
			outcome.ReportJSON, outcome.ToolOutput = string(data), result.toolOutput
		}
		if want != nil && !reflect.DeepEqual(outcome, *want) {
			return outcome, fmt.Errorf("legacy runner outcome differs from recorded parent: got %+v want %+v", outcome, *want)
		}
		return outcome, nil
	}
}

func runnerBoundaryRecordLegacy(t *testing.T, tc client.Client, filename, scenario string) {
	t.Helper()
	taskQueue := "runner-boundary-" + scenario
	w := worker.New(tc, taskQueue, worker.Options{})
	w.RegisterWorkflowWithOptions(runnerBoundaryLegacyReplayWorkflow(t, scenario, nil, nil), workflow.RegisterOptions{Name: runnerBoundaryLegacyWorkflow})
	w.RegisterActivityWithOptions(runnerBoundaryCommandActivity, activity.RegisterOptions{Name: runnerBoundaryActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	run, runErr := tc.ExecuteWorkflow(t.Context(), client.StartWorkflowOptions{ID: taskQueue, TaskQueue: taskQueue}, runnerBoundaryLegacyWorkflow)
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
