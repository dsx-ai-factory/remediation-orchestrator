// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
)

type recordingCommandExecutor struct {
	commands  []command.ExecuteCommandArgs
	results   []*command.ExecuteCommandResult
	errors    []error
	delays    []time.Duration
	onExecute func(index int)
}

func (e *recordingCommandExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	e.commands = append(e.commands, args)
	index := len(e.commands) - 1
	if index < len(e.delays) && e.delays[index] > 0 {
		if err := workflow.Sleep(ctx, e.delays[index]); err != nil {
			return nil, err
		}
	}
	if e.onExecute != nil {
		e.onExecute(index)
	}
	if index < len(e.errors) && e.errors[index] != nil {
		return nil, e.errors[index]
	}
	if index < len(e.results) {
		return e.results[index], nil
	}
	return &command.ExecuteCommandResult{}, nil
}

type recordingDirectoryUploader struct {
	requests []filetransfer.UploadDirectoryArgs
	err      error
}

type recordingWorkflowLogger struct {
	warnings []recordedWorkflowLog
}

type recordedWorkflowLog struct {
	message string
	fields  []interface{}
}

type timedRunResult struct {
	Result  RunResult
	Elapsed time.Duration
}

func (*recordingWorkflowLogger) Debug(string, ...interface{}) {}
func (*recordingWorkflowLogger) Info(string, ...interface{})  {}
func (l *recordingWorkflowLogger) Warn(message string, fields ...interface{}) {
	l.warnings = append(l.warnings, recordedWorkflowLog{message: message, fields: fields})
}
func (*recordingWorkflowLogger) Error(string, ...interface{}) {}

func (u *recordingDirectoryUploader) UploadDirectory(_ workflow.Context, args filetransfer.UploadDirectoryArgs) error {
	u.requests = append(u.requests, args)
	return u.err
}

func mustNewTestModule(t *testing.T, executor *recordingCommandExecutor, uploader directoryUploader) *Module {
	t.Helper()
	module, err := NewModule(&ModuleConfig{}, executor, uploader)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func runTestWorkflow(t *testing.T, module *Module, request RunRequest, logger *recordingWorkflowLogger) (RunResult, error) {
	t.Helper()
	suite := &testsuite.WorkflowTestSuite{}
	if logger != nil {
		suite.SetLogger(logger)
	}
	environment := suite.NewTestWorkflowEnvironment()
	environment.ExecuteWorkflow(func(ctx workflow.Context) (RunResult, error) {
		return module.Run(ctx, request)
	})
	if err := environment.GetWorkflowError(); err != nil {
		return RunResult{}, err
	}
	var result RunResult
	if err := environment.GetWorkflowResult(&result); err != nil {
		t.Fatalf("GetWorkflowResult() error = %v", err)
	}
	return result, nil
}

var (
	completeOK = &command.ExecuteCommandResult{Stdout: statusPrefix + "complete:ok:0\n"}
	cleanupOK  = &command.ExecuteCommandResult{ExitCode: 0}
)

func producerResultCommand(t *testing.T, payload resultPayload, statusLine string) *command.ExecuteCommandResult {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return &command.ExecuteCommandResult{Stdout: statusPrefix + statusLine + "\n" + resultsPrefix + base64.StdEncoding.EncodeToString(encoded) + "\n"}
}

func TestRunCommandErrorRetryPolicy(t *testing.T) {
	for _, test := range []struct {
		errorType                string
		stop                     bool
		wantCommands, wantTimers int
	}{
		{"SSHSecretNotFoundError", true, 1, 0},
		{"SSHConnectTimeoutError", false, 3, 1},
	} {
		t.Run(test.errorType, func(t *testing.T) {
			environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			environment.RegisterActivityWithOptions(func(context.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				calls++
				if calls == 1 {
					return nil, temporal.NewNonRetryableApplicationError("command unavailable", test.errorType, nil)
				}
				return completeOK, nil
			}, activity.RegisterOptions{Name: enrootReplayActivityName})
			timers := 0
			environment.SetOnTimerScheduledListener(func(string, time.Duration) { timers++ })
			executor := &enrootReplayCommandExecutor{}
			uploader := &recordingDirectoryUploader{}
			module, err := NewModule(&ModuleConfig{}, executor, uploader)
			if err != nil {
				t.Fatal(err)
			}
			request := validRunRequest()
			if test.stop {
				request.LogUploadPrefix = "logs"
			}
			request.RetryPolicy.MaximumAttempts = 3
			request.RetryPolicy.InitialInterval = 15 * time.Minute
			request.RetryPolicy.BackoffFactor = 2
			preservesBoundaryError := false
			preservesApplicationError := false
			environment.ExecuteWorkflow(func(ctx workflow.Context) (RunResult, error) {
				result, runErr := module.Run(ctx, request)
				preservesBoundaryError = errors.Is(runErr, executor.lastError)
				var applicationError *temporal.ApplicationError
				preservesApplicationError = errors.As(runErr, &applicationError) && applicationError.Type() == test.errorType && applicationError.NonRetryable()
				return result, runErr
			})
			err = environment.GetWorkflowError()
			if test.stop {
				if err == nil || !preservesApplicationError || !preservesBoundaryError {
					t.Fatalf("Run() error = %v, want original missing-secret boundary and application error", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				var result RunResult
				if err := environment.GetWorkflowResult(&result); err != nil {
					t.Fatal(err)
				}
				if result.Result != ResultPass || len(result.Attempts) != 2 || result.Attempts[0].Category != CategoryTransport || !result.Attempts[0].Retryable {
					t.Fatalf("Run() = %#v, want transport failure then PASS", result)
				}
			}
			if len(executor.commands) != test.wantCommands || timers != test.wantTimers || len(uploader.requests) != 0 {
				t.Fatalf("commands=%d timers=%d uploads=%d, want %d/%d/0", len(executor.commands), timers, len(uploader.requests), test.wantCommands, test.wantTimers)
			}
		})
	}
}

func TestRunPreservesNestedRetryPolicy(t *testing.T) {
	failure := func(category string) *command.ExecuteCommandResult {
		return producerResultCommand(t, resultPayload{Result: ResultFail, Category: category, Message: "retryable workload failure", Retryable: true}, "start:failed:17")
	}
	producerPass := producerResultCommand(t, resultPayload{Result: ResultPass, Category: "test"}, "complete:ok:0")
	nestedPolicy := RetryPolicy{
		MaximumAttempts: 2, InitialInterval: 15 * time.Minute, BackoffFactor: 2, RetryableCategories: []string{"INFRA_*"},
		Execution: ExecutionRetryPolicy{MaximumAttempts: 4, Interval: 30 * time.Second},
	}
	groupPolicy := nestedPolicy
	groupPolicy.Execution.GroupTimeout = time.Minute
	type attemptExpectation struct {
		group, execution uint
		source           ResultSource
	}
	tests := []struct {
		name                     string
		results                  []*command.ExecuteCommandResult
		errors                   []error
		delays                   []time.Duration
		policy                   RetryPolicy
		timeout                  time.Duration
		wantResult, wantCategory string
		wantSource               ResultSource
		wantAttemptCategories    []string
		wantAttempts             []attemptExpectation
		wantCommands             int
		wantElapsed              time.Duration
		check                    func(*testing.T, *recordingCommandExecutor)
	}{
		{
			name:    "transport failure skips remaining immediate executions",
			results: []*command.ExecuteCommandResult{nil, completeOK}, errors: []error{errors.New("temporary transport failure")}, policy: nestedPolicy,
			wantResult: ResultPass, wantCategory: CategorySuccess, wantSource: ResultSourceRuntime,
			wantAttemptCategories: []string{CategoryTransport, CategorySuccess},
			wantAttempts:          []attemptExpectation{{1, 1, ResultSourceRuntime}, {2, 1, ResultSourceRuntime}}, wantCommands: 3, wantElapsed: 15 * time.Minute,
		},
		{
			name:    "unselected result exhausts only immediate executions",
			results: []*command.ExecuteCommandResult{failure("EUD"), failure("EUD"), failure("EUD"), failure("EUD")}, policy: nestedPolicy,
			wantResult: ResultFail, wantCategory: "EUD", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"EUD", "EUD", "EUD", "EUD"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {1, 2, ResultSourceProducer}, {1, 3, ResultSourceProducer}, {1, 4, ResultSourceProducer}}, wantCommands: 5, wantElapsed: 90 * time.Second,
		},
		{
			name:    "selected result starts an outer group after immediate executions",
			results: []*command.ExecuteCommandResult{failure("INFRA_TEST"), failure("INFRA_TEST"), failure("INFRA_TEST"), failure("INFRA_TEST"), completeOK}, policy: nestedPolicy,
			wantResult: ResultPass, wantCategory: CategorySuccess, wantSource: ResultSourceRuntime, wantAttemptCategories: []string{"INFRA_TEST", "INFRA_TEST", "INFRA_TEST", "INFRA_TEST", CategorySuccess},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {1, 2, ResultSourceProducer}, {1, 3, ResultSourceProducer}, {1, 4, ResultSourceProducer}, {2, 1, ResultSourceRuntime}}, wantCommands: 6, wantElapsed: 16*time.Minute + 30*time.Second,
		},
		{
			name: "zero execution policy defaults to one execution", results: []*command.ExecuteCommandResult{failure("INFRA_TEST"), completeOK},
			policy:     RetryPolicy{MaximumAttempts: 2, InitialInterval: 15 * time.Minute, BackoffFactor: 2, RetryableCategories: []string{"INFRA_*"}},
			wantResult: ResultPass, wantCategory: CategorySuccess, wantSource: ResultSourceRuntime, wantAttemptCategories: []string{"INFRA_TEST", CategorySuccess},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {2, 1, ResultSourceRuntime}}, wantCommands: 3, wantElapsed: 15 * time.Minute,
		},
		{
			name: "accepts success after dispatch delay exceeds group budget", results: []*command.ExecuteCommandResult{producerPass}, delays: []time.Duration{90 * time.Second}, policy: groupPolicy,
			wantResult: ResultPass, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}}, wantCommands: 2, wantElapsed: 90 * time.Second,
			check: func(t *testing.T, e *recordingCommandExecutor) {
				if got := e.commands[0].Timeout; got != time.Minute {
					t.Fatalf("first command timeout = %s, want 1m despite dispatch delay", got)
				}
			},
		},
		{
			// Model queue/connection latency after budgets are fixed: prior elapsed
			// time reduces the next budget, but that dispatch can still finish late.
			name: "charges prior dispatch delay but permits retry overrun", results: []*command.ExecuteCommandResult{failure("test"), producerPass}, delays: []time.Duration{10 * time.Second, 30 * time.Second},
			policy:     RetryPolicy{MaximumAttempts: 1, Execution: ExecutionRetryPolicy{MaximumAttempts: 2, Interval: 30 * time.Second, GroupTimeout: time.Minute}},
			wantResult: ResultPass, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"test", "test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {1, 2, ResultSourceProducer}}, wantCommands: 3, wantElapsed: 70 * time.Second,
			check: func(t *testing.T, e *recordingCommandExecutor) {
				if got := e.commands[1].Environment["MAESTRO_CONTAINER_TIMEOUT_SECONDS"]; got != "20" {
					t.Fatalf("second execution timeout = %q, want 20", got)
				}
				if got := e.commands[1].Timeout; got != 20*time.Second {
					t.Fatalf("second command timeout = %s, want 20s", got)
				}
			},
		},
		{
			name: "generated timeout without zero phase budgets", timeout: time.Second,
			policy:     RetryPolicy{MaximumAttempts: 1, Execution: ExecutionRetryPolicy{MaximumAttempts: 1, GroupTimeout: time.Second}},
			wantResult: ResultFail, wantCategory: CategoryTimeout, wantSource: ResultSourceRuntime, wantAttemptCategories: []string{CategoryTimeout},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceRuntime}}, wantCommands: 0,
		},
		{
			name: "preserves producer result when execution group timeout exhausted", results: []*command.ExecuteCommandResult{failure("test")}, delays: []time.Duration{40 * time.Second}, policy: groupPolicy,
			wantResult: ResultFail, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}}, wantCommands: 2, wantElapsed: time.Minute,
		},
		{
			name: "retries selected producer result after execution group timeout", results: []*command.ExecuteCommandResult{failure("INFRA_TEST"), producerPass}, delays: []time.Duration{40 * time.Second}, policy: groupPolicy,
			wantResult: ResultPass, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"INFRA_TEST", "test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {2, 1, ResultSourceProducer}}, wantCommands: 3, wantElapsed: 16 * time.Minute,
		},
		{
			name: "retries prior producer result when remaining group budget cannot dispatch", results: []*command.ExecuteCommandResult{failure("INFRA_TEST"), producerPass}, delays: []time.Duration{20 * time.Second},
			policy:     RetryPolicy{MaximumAttempts: 2, BackoffFactor: 1, RetryableCategories: []string{"INFRA_*"}, Execution: ExecutionRetryPolicy{MaximumAttempts: 2, Interval: 30 * time.Second, GroupTimeout: time.Minute}},
			wantResult: ResultPass, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"INFRA_TEST", "test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {2, 1, ResultSourceProducer}}, wantCommands: 3, wantElapsed: 50 * time.Second,
		},
		{
			name: "preserves producer result when execution consumes group timeout", results: []*command.ExecuteCommandResult{failure("test")}, delays: []time.Duration{time.Minute}, policy: groupPolicy,
			wantResult: ResultFail, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}}, wantCommands: 2, wantElapsed: time.Minute,
		},
		{
			name: "resets outer group budget after dispatch overrun", results: []*command.ExecuteCommandResult{failure("INFRA_TEST"), producerPass}, delays: []time.Duration{90 * time.Second}, policy: groupPolicy,
			wantResult: ResultPass, wantCategory: "test", wantSource: ResultSourceProducer, wantAttemptCategories: []string{"INFRA_TEST", "test"},
			wantAttempts: []attemptExpectation{{1, 1, ResultSourceProducer}, {2, 1, ResultSourceProducer}}, wantCommands: 3, wantElapsed: 16*time.Minute + 30*time.Second,
			check: func(t *testing.T, e *recordingCommandExecutor) {
				if got := e.commands[1].Timeout; got != time.Minute {
					t.Fatalf("new group's command timeout = %s, want fresh 1m budget", got)
				}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			executor := &recordingCommandExecutor{results: append(append([]*command.ExecuteCommandResult(nil), test.results...), cleanupOK), errors: test.errors, delays: test.delays}
			module := mustNewTestModule(t, executor, nil)
			environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			environment.ExecuteWorkflow(func(ctx workflow.Context) (timedRunResult, error) {
				started := workflow.Now(ctx)
				request := validRunRequest()
				request.RetryPolicy = test.policy
				if test.timeout != 0 {
					request.Timeout = test.timeout
				}
				result, err := module.Run(ctx, request)
				return timedRunResult{Result: result, Elapsed: workflow.Now(ctx).Sub(started)}, err
			})
			if err := environment.GetWorkflowError(); err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			var got timedRunResult
			if err := environment.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			if got.Result.Result != test.wantResult || got.Result.Category != test.wantCategory || got.Result.Source != test.wantSource {
				t.Fatalf("Run() result = %#v, want %s/%s from %s", got.Result, test.wantResult, test.wantCategory, test.wantSource)
			}
			if got.Elapsed != test.wantElapsed {
				t.Fatalf("elapsed = %s, want %s", got.Elapsed, test.wantElapsed)
			}
			if len(executor.commands) != test.wantCommands {
				t.Fatalf("commands = %d, want %d", len(executor.commands), test.wantCommands)
			}
			if len(got.Result.Attempts) != len(test.wantAttempts) {
				t.Fatalf("attempts = %#v, want %d", got.Result.Attempts, len(test.wantAttempts))
			}
			for i, want := range test.wantAttempts {
				attempt := got.Result.Attempts[i]
				if attempt.Number != uint(i+1) || attempt.Group != want.group || attempt.Execution != want.execution || attempt.Source != want.source || attempt.Category != test.wantAttemptCategories[i] {
					t.Fatalf("attempt %d = %#v, want group %d execution %d source %s category %s", i+1, attempt, want.group, want.execution, want.source, test.wantAttemptCategories[i])
				}
				if attempt.Source == ResultSourceProducer && attempt.Result == ResultFail && (attempt.Message != "retryable workload failure" || attempt.ExitCode != 17) {
					t.Fatalf("producer diagnostics lost: %#v", attempt)
				}
				if test.wantCommands > 0 {
					if directory := executor.commands[i].Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"]; !strings.HasSuffix(directory, fmt.Sprintf("/logs/attempt-%d", i+1)) {
						t.Fatalf("attempt %d log directory = %q", i+1, directory)
					}
				}
			}
			if test.check != nil {
				test.check(t, executor)
			}
		})
	}
}

func TestRunCancellationStopsRetryWithoutUploadOrCleanup(t *testing.T) {
	for _, innerRetry := range []bool{false, true} {
		t.Run(fmt.Sprintf("inner_retry_%t", innerRetry), func(t *testing.T) {
			executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
				producerResultCommand(t, resultPayload{Result: ResultFail, Category: "INFRA_TEST", Message: "retryable workload failure", Retryable: true}, "start:failed:17"),
			}}
			uploader := &recordingDirectoryUploader{}
			module := mustNewTestModule(t, executor, uploader)
			request := validRunRequest()
			request.LogUploadPrefix = "logs"
			request.RetryPolicy = RetryPolicy{
				MaximumAttempts: 2, InitialInterval: time.Minute, BackoffFactor: 1,
				RetryableCategories: []string{"INFRA_*"},
			}
			if innerRetry {
				request.RetryPolicy.Execution = ExecutionRetryPolicy{MaximumAttempts: 2, Interval: time.Minute}
			}
			suite := &testsuite.WorkflowTestSuite{}
			environment := suite.NewTestWorkflowEnvironment()
			environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
			environment.ExecuteWorkflow(func(ctx workflow.Context) (RunResult, error) {
				return module.Run(ctx, request)
			})
			if err := environment.GetWorkflowError(); !temporal.IsCanceledError(err) {
				t.Fatalf("Run() error = %v, want cancellation", err)
			}
			if len(executor.commands) != 1 || len(uploader.requests) != 0 {
				t.Fatalf("canceled run issued %d commands and %d uploads, want only initial attempt", len(executor.commands), len(uploader.requests))
			}
		})
	}
}

func TestRunSnapshotsImportTimeoutPolicyAcrossRetries(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		producerResultCommand(t, resultPayload{Result: ResultFail, Category: "caller", Message: "retryable workload failure", Retryable: true}, "start:failed:17"),
		completeOK,
		cleanupOK,
	}}
	module := mustNewTestModule(t, executor, nil)
	executor.onExecute = func(index int) {
		if index == 0 {
			module.imageImportTimeout = time.Second
			module.importRetryAllowance = 2 * time.Second
		}
	}
	request := validRunRequest()
	request.RetryPolicy = RetryPolicy{
		MaximumAttempts:     2,
		RetryableCategories: []string{"caller"},
	}
	result, err := runTestWorkflow(t, module, request, nil)
	if err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if result.Result != ResultPass || len(executor.commands) != 3 {
		t.Fatalf("Run() result = %#v, commands = %d, want PASS with two attempts and cleanup", result, len(executor.commands))
	}
	for index := range 2 {
		environment := executor.commands[index].Environment
		if environment["MAESTRO_IMPORT_TIMEOUT_SECONDS"] != "600" || environment["MAESTRO_IMPORT_MAX_DURATION_SECONDS"] != "1200" {
			t.Fatalf("attempt %d import budgets = %q/%q, want snapshotted 600/1200", index+1, environment["MAESTRO_IMPORT_TIMEOUT_SECONDS"], environment["MAESTRO_IMPORT_MAX_DURATION_SECONDS"])
		}
	}
}

func TestRunLogsRetainedDirectoryAfterFinalTransportError(t *testing.T) {
	executor := &recordingCommandExecutor{errors: []error{errors.New("connection lost")}}
	logger := &recordingWorkflowLogger{}
	_, err := runTestWorkflow(t, mustNewTestModule(t, executor, nil), validRunRequest(), logger)
	if err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("Run() workflow error = %v, want transport failure", err)
	}
	if len(executor.commands) != 1 {
		t.Fatalf("ExecuteCommand() calls = %d, want no cleanup while remote state is uncertain", len(executor.commands))
	}
	for _, warning := range logger.warnings {
		for index := 0; index+1 < len(warning.fields); index += 2 {
			if warning.fields[index] != "run_directory" {
				continue
			}
			runDirectory, ok := warning.fields[index+1].(string)
			if warning.message == "Container run retained node-local files after transport failure" && ok && strings.HasPrefix(runDirectory, "/tmp/container-tests/run-") && !strings.HasSuffix(runDirectory, "/logs") {
				return
			}
		}
	}
	t.Fatalf("workflow warnings = %#v, want retained run directory", logger.warnings)
}

func TestRunTreatsCompletedProtocolFailureAsTerminal(t *testing.T) {
	stderr := "wrapper terminated: " + strings.Repeat("x", maxDiagnosticBytes*2)
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		{ExitCode: 143, Stderr: stderr},
		cleanupOK,
	}}
	request := validRunRequest()
	request.RetryPolicy.MaximumAttempts = 3
	result, err := runTestWorkflow(t, mustNewTestModule(t, executor, nil), request, nil)
	if err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if result.Result != ResultFail || result.Category != CategoryTransport || result.Retryable || result.ExitCode != 143 {
		t.Fatalf("Run() result = %#v, want terminal protocol failure", result)
	}
	if !strings.Contains(result.Message, "exit code 143") || !strings.Contains(result.Message, "wrapper terminated") {
		t.Fatalf("Run() message = %q, want exit code and stderr", result.Message)
	}
	if len(result.Message) > maxDiagnosticBytes {
		t.Fatalf("Run() message length = %d, want at most %d", len(result.Message), maxDiagnosticBytes)
	}
	if len(result.Attempts) != 1 || result.Attempts[0].ExitCode != 143 || result.Attempts[0].Retryable {
		t.Fatalf("Run() attempts = %#v, want one terminal attempt", result.Attempts)
	}
	if len(executor.commands) != 2 {
		t.Fatalf("ExecuteCommand() calls = %d, want one attempt then cleanup", len(executor.commands))
	}
}
