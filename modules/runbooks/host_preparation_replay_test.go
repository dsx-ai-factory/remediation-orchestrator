// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

const (
	hostReplayActivity = "host-boundary/execute"
	hostReplayWorkflow = "host-boundary/workflow"
)

// Protected fixtures were recorded with parent production source. Compare the
// entire command payload and outcome, not only Temporal command determinism.
func TestHostPreparationRecordedHistory(t *testing.T) {
	t.Parallel()
	directory := os.Getenv("HOST_BOUNDARY_HISTORY_DIR")
	if directory == "" {
		t.Skip("set HOST_BOUNDARY_HISTORY_DIR to replay protected baseline histories")
	}
	scenarios := []string{"directory", "directory-legacy"}
	for _, scenario := range scenarios {
		scenario := scenario
		t.Run(scenario, func(t *testing.T) {
			replayHostHistory(t, directory, scenario, hostPreparationReplayWorkflow)
		})
	}
}

type hostReplayExecutor struct {
	expected []command.ExecuteCommandArgs
	calls    int
	mismatch error
}

func (e *hostReplayExecutor) ExecuteCommand(ctx workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if e.expected != nil && (e.calls >= len(e.expected) || !reflect.DeepEqual(a, e.expected[e.calls])) {
		e.mismatch = fmt.Errorf("host command %d differs from parent", e.calls)
		return nil, e.mismatch
	}
	e.calls++
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1}})
	var result command.ExecuteCommandResult
	err := workflow.ExecuteActivity(ctx, hostReplayActivity, a).Get(ctx, &result)
	return &result, err
}

type hostReplayOutcome struct {
	Result   json.RawMessage
	Error    string
	Mismatch string `json:",omitempty"`
}

func hostPreparationReplayWorkflow(_ string, expected []command.ExecuteCommandArgs, observed func(hostReplayOutcome)) func(workflow.Context) error {
	return func(ctx workflow.Context) error {
		e := &hostReplayExecutor{expected: expected}
		result, err := CreateDirectoryProdRunbook(ctx, &Module{command: e, maestroGroup: "operators"}, &CreateDirectoryArgs{nodeID: "node-1", dirPath: "/tmp/operator-test"})
		serialized, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return marshalErr
		}
		outcome := hostReplayOutcome{Result: serialized}
		if err != nil {
			outcome.Error = err.Error()
		}
		if e.mismatch != nil {
			outcome.Mismatch = e.mismatch.Error()
		}
		if expected != nil && e.calls != len(expected) {
			outcome.Mismatch = fmt.Sprintf("commands consumed=%d expected=%d", e.calls, len(expected))
		}
		observed(outcome)
		if outcome.Mismatch != "" {
			return fmt.Errorf("%s", outcome.Mismatch)
		}
		return err
	}
}

// replayHostHistory checks frozen command payloads and observable outcomes in
// addition to Temporal determinism. The fixtures remain outside the source tree.
func replayHostHistory(t *testing.T, directory, scenario string, build func(string, []command.ExecuteCommandArgs, func(hostReplayOutcome)) func(workflow.Context) error) {
	t.Helper()
	filename := filepath.Join(directory, scenario+".json")
	data, readErr := os.ReadFile(filename)
	if readErr != nil {
		t.Fatal(readErr)
	}
	history := &historypb.History{}
	if err := protojson.Unmarshal(data, history); err != nil {
		t.Fatal(err)
	}
	var expected []command.ExecuteCommandArgs
	for _, event := range history.Events {
		attributes := event.GetActivityTaskScheduledEventAttributes()
		if attributes == nil || attributes.GetActivityType().GetName() != hostReplayActivity {
			continue
		}
		var invocation command.ExecuteCommandArgs
		if err := converter.GetDefaultDataConverter().FromPayloads(attributes.Input, &invocation); err != nil {
			t.Fatal(err)
		}
		expected = append(expected, invocation)
	}
	if len(expected) == 0 && scenario != "triage-legacy" {
		t.Fatal("history has no host commands")
	}
	outcomeData, err := os.ReadFile(filename + ".outcome")
	if err != nil {
		t.Fatal(err)
	}
	var want hostReplayOutcome
	if err := json.Unmarshal(outcomeData, &want); err != nil {
		t.Fatal(err)
	}
	var got *hostReplayOutcome
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(build(scenario, expected, func(outcome hostReplayOutcome) { got = &outcome }), workflow.RegisterOptions{Name: hostReplayWorkflow})
	started := history.Events[0].GetWorkflowExecutionStartedEventAttributes()
	if err := replayer.ReplayWorkflowHistoryWithOptions(temporallog.NewStructuredLogger(slogt.New(t)), history, worker.ReplayWorkflowHistoryOptions{OriginalExecution: workflow.Execution{ID: started.GetWorkflowId(), RunID: started.GetOriginalExecutionRunId()}}); err != nil {
		t.Fatal(err)
	}
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("observable outcome differs: got=%+v want=%+v", got, want)
	}
	t.Logf("replayed %s: %d commands, %d events", scenario, len(expected), len(history.Events))
}

func (e *hostReplayExecutor) WaitForResponse(ctx workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	payload, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	_, err = e.ExecuteCommand(ctx, command.ExecuteCommandArgs{NodeID: a.NodeID, Command: "synthetic-wait-response", Args: []string{string(payload)}})
	return &command.WaitForResponseResult{Reachable: true, Attempts: 1}, err
}
