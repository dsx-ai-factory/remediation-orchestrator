// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/historytest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

const (
	enrootReplayWorkflowName = "enroot-target-attempt-replay"
	enrootReplayActivityName = "enroot-target-attempt-replay/execute"
	enrootReplayTaskQueue    = "enroot-target-attempt-replay"
	enrootReplayRunID        = "target-run"
	enrootReplayNonce        = "target-nonce"
	targetAttemptScriptSHA   = "a4427e92e3e796f9db1241990def119d471b7b79d9fcfa924490784dfdf0bbb8"
)

var enrootReplayActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: time.Hour,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 1,
	},
}

type enrootReplayCommandExecutor struct {
	commands  []command.ExecuteCommandArgs
	lastError error
}

func (e *enrootReplayCommandExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	e.commands = append(e.commands, args)
	ctx = workflow.WithActivityOptions(ctx, enrootReplayActivityOptions)
	var result command.ExecuteCommandResult
	if err := workflow.ExecuteActivity(ctx, enrootReplayActivityName, args).Get(ctx, &result); err != nil {
		e.lastError = fmt.Errorf("command boundary: %w", err)
		return nil, e.lastError
	}
	return &result, nil
}

func TestRunReplaysSerializedSecretTransportCohorts(t *testing.T) {
	for _, version := range []workflow.Version{workflow.DefaultVersion, attemptTimeoutProtocolVersion} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			executor := &enrootReplayCommandExecutor{}
			b := enrootReplayBuilder(t)
			if version != workflow.DefaultVersion {
				b.Version(attemptTimeoutProtocolChangeID, version)
			}
			b.Activity(enrootReplayActivityName, enrootSecretProtocolArgs(version, 1), producerResultCommand(t, resultPayload{Result: ResultFail, Category: "INFRA_TEST", Message: "retryable workload failure", Retryable: true}, "start:failed:17"))
			b.Timer(time.Minute)
			b.Activity(enrootReplayActivityName, enrootSecretProtocolArgs(version, 2), *completeOK)
			module, err := NewModule(&ModuleConfig{}, executor, nil)
			if err != nil {
				t.Fatal(err)
			}
			historytest.Replay(t, b.Build(), enrootReplayWorkflowName, func(ctx workflow.Context) error {
				request := validRunRequest()
				request.LogUploadPrefix = "logs"
				request.Environment = map[string]string{"LITERAL": "literal\nSECOND=value"}
				if version == workflow.DefaultVersion {
					// Typed secrets did not exist in this cohort; preserve its original payload.
					request.Environment["PRIVATE"] = "{secret:PRIVATE_VALUE}"
				} else {
					request.SecretEnvironment = map[string]SecretReference{"PRIVATE": {Placeholder: "{secret:PRIVATE_VALUE}"}}
				}
				request.RetryPolicy.MaximumAttempts = 2
				request.RetryPolicy.InitialInterval = time.Minute
				request.RetryPolicy.RetryableCategories = []string{"INFRA_*"}
				result, err := module.Run(ctx, request)
				if err != nil {
					return err
				}
				if result.Result != ResultPass || result.Source != ResultSourceRuntime {
					return fmt.Errorf("replayed result = %#v, want generated PASS", result)
				}
				return nil
			})
			if len(executor.commands) != 2 {
				t.Fatalf("continued attempts = %d, want 2", len(executor.commands))
			}
			for i, args := range executor.commands {
				assertSecretProtocolArgs(t, args, version, i+1)
			}
		})
	}
}

func assertSecretProtocolArgs(t *testing.T, actual command.ExecuteCommandArgs, version workflow.Version, attempt int) {
	t.Helper()
	want := enrootSecretProtocolArgs(version, attempt)
	if actual.Timeout != want.Timeout || !reflect.DeepEqual(actual.Environment, want.Environment) {
		t.Fatalf("cohort %d activity payload changed: got %#v, want %#v", version, actual.Environment, want.Environment)
	}
	if version == workflow.DefaultVersion {
		wantHash := targetAttemptScriptSHA
		if got := fmt.Sprintf("%x", sha256.Sum256([]byte(actual.Command))); got != wantHash {
			t.Fatalf("cohort %d script SHA = %s, want %s", version, got, wantHash)
		}
	} else if actual.Command != want.Command {
		t.Fatal("new protocol did not select the secure environment callback script")
	}
}

func enrootSecretProtocolArgs(version workflow.Version, attempt int) command.ExecuteCommandArgs {
	args := enrootTargetAttemptArgs()
	args.Environment["MAESTRO_CONTAINER_NAME"] = strings.TrimSuffix(args.Environment["MAESTRO_CONTAINER_NAME"], "attempt-1") + fmt.Sprintf("attempt-%d", attempt)
	args.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] = strings.TrimSuffix(args.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"], "attempt-1") + fmt.Sprintf("attempt-%d", attempt)
	args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_COUNT"] = "2"
	args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_0_NAME"] = "LITERAL"
	args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_0_VALUE"] = "literal\nSECOND=value"
	args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_1_NAME"] = "PRIVATE"
	args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_1_VALUE"] = "{secret:PRIVATE_VALUE}"
	if version != workflow.DefaultVersion {
		args.Command = attemptTimeoutScript
		args.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] = "1260"
		args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_0_SECRET"] = "false"
		args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_1_SECRET"] = "true"
	}
	return args
}

func TestRunReplaysMissingSecretOuterRetryBeforeMarker(t *testing.T) {
	executor := &enrootReplayCommandExecutor{}
	module, err := NewModule(&ModuleConfig{}, executor, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := enrootReplayBuilder(t)
	b.ActivityFailed(enrootReplayActivityName, enrootTargetAttemptArgs(), temporal.NewNonRetryableApplicationError("secret not authorized or loaded", "SSHSecretNotFoundError", nil))
	b.Timer(15 * time.Minute)
	second := enrootTargetAttemptArgs()
	second.Environment["MAESTRO_CONTAINER_NAME"] = strings.TrimSuffix(second.Environment["MAESTRO_CONTAINER_NAME"], "attempt-1") + "attempt-2"
	second.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] = strings.TrimSuffix(second.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"], "attempt-1") + "attempt-2"
	b.Activity(enrootReplayActivityName, second, *completeOK)
	historytest.Replay(t, b.Build(), enrootReplayWorkflowName, func(ctx workflow.Context) error {
		request := validRunRequest()
		request.LogUploadPrefix = "logs"
		request.RetryPolicy.MaximumAttempts = 2
		request.RetryPolicy.InitialInterval = 15 * time.Minute
		result, err := module.Run(ctx, request)
		if err != nil {
			return err
		}
		if result.Result != ResultPass || len(result.Attempts) != 2 || result.Attempts[0].Category != CategoryTransport {
			return fmt.Errorf("replayed result = %#v, want missing-secret transport failure then PASS", result)
		}
		return nil
	})
	if len(executor.commands) != 2 {
		t.Fatalf("commands = %d, want two recorded attempts", len(executor.commands))
	}
	for i, want := range []command.ExecuteCommandArgs{enrootTargetAttemptArgs(), second} {
		if !reflect.DeepEqual(executor.commands[i], want) {
			t.Fatalf("missing-secret attempt %d = %#v, want %#v", i+1, executor.commands[i], want)
		}
	}
}

func TestRunReplaysNewFeaturesAfterLegacyInvocation(t *testing.T) {
	t.Parallel()
	for _, feature := range []string{"secret environment", "group timeout"} {
		feature := feature
		t.Run(feature, func(t *testing.T) {
			t.Parallel()
			request := validRunRequest()
			request.LogUploadPrefix = "logs"
			want := enrootTargetAttemptArgs()
			want.Command = attemptTimeoutScript
			want.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] = "1260"
			switch feature {
			case "secret environment":
				request.Environment = map[string]string{"LITERAL": "literal\nSECOND=value"}
				request.SecretEnvironment = map[string]SecretReference{"PRIVATE": {Placeholder: "{secret:PRIVATE_VALUE}"}}
				want = enrootSecretProtocolArgs(attemptTimeoutProtocolVersion, 1)
			case "group timeout":
				request.RetryPolicy.Execution.GroupTimeout = 5 * time.Minute
				request.RetryPolicy.Execution.MaximumAttempts = 2
				request.RetryPolicy.Execution.Interval = 3 * time.Minute
				want.Timeout = 5 * time.Minute
				want.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] = "270"
			}
			const nonce = "new-invocation"
			paths := runPathsWithNonce(request.OutputRoot, "ReplayId", enrootReplayRunID, nonce)
			want.Environment["MAESTRO_CONTAINER_NAME"] = paths.containerName + "-attempt-1"
			want.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] = paths.logDirectory + "/attempt-1"
			want.Environment["MAESTRO_CONTAINER_SQUASH_PATH"] = paths.squashPath

			b := enrootReplayBuilder(t)
			b.Activity(enrootReplayActivityName, enrootTargetAttemptArgs(), *completeOK)
			b.SideEffect(attemptTimeoutPolicy{ImageImportTimeout: defaultImageImportTimeout, ImportRetryAllowance: defaultImageImportRetryAllowance})
			b.SideEffect(nonce)
			expectedCommands := []command.ExecuteCommandArgs{enrootTargetAttemptArgs(), want}
			if feature == "group timeout" {
				b.Activity(enrootReplayActivityName, want, producerResultCommand(t, resultPayload{Result: ResultFail, Category: "test", Retryable: true}, "start:failed:17"))
				b.Timer(3 * time.Minute)
				retry := want
				retry.Environment = maps.Clone(want.Environment)
				retry.Timeout = 2 * time.Minute
				retry.Environment["MAESTRO_CONTAINER_NAME"] = paths.containerName + "-attempt-2"
				retry.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] = paths.logDirectory + "/attempt-2"
				retry.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] = "108"
				retry.Environment["MAESTRO_CONTAINER_CLEANUP_TIMEOUT_SECONDS"] = "6"
				retry.Environment["MAESTRO_CONTAINER_CLEANUP_KILL_AFTER_SECONDS"] = "6"
				b.Activity(enrootReplayActivityName, retry, *completeOK)
				expectedCommands = append(expectedCommands, retry)
			} else {
				b.Activity(enrootReplayActivityName, want, *completeOK)
			}
			executor := &enrootReplayCommandExecutor{}
			module, err := NewModule(&ModuleConfig{}, executor, nil)
			if err != nil {
				t.Fatal(err)
			}
			historytest.Replay(t, b.Build(), enrootReplayWorkflowName, func(ctx workflow.Context) error {
				legacyRequest := validRunRequest()
				legacyRequest.LogUploadPrefix = "logs"
				if _, err := module.Run(ctx, legacyRequest); err != nil {
					return err
				}
				result, err := module.Run(ctx, request)
				if err != nil {
					return err
				}
				if result.Result != ResultPass {
					return fmt.Errorf("new invocation result = %#v, want PASS", result)
				}
				return nil
			})
			if len(executor.commands) != len(expectedCommands) {
				t.Fatalf("commands = %d, want %d", len(executor.commands), len(expectedCommands))
			}
			for i, expected := range expectedCommands {
				if !reflect.DeepEqual(executor.commands[i], expected) {
					t.Errorf("invocation %d selected wrong protocol or activity payload: timeout = %s, environment = %#v", i+1, executor.commands[i].Timeout, executor.commands[i].Environment)
				}
			}
		})
	}
}

func enrootReplayBuilder(t *testing.T) *historytest.Builder {
	t.Helper()
	b := historytest.New(t, enrootReplayWorkflowName, enrootReplayTaskQueue, historytest.WithOriginalRunID(enrootReplayRunID))
	b.SideEffect(attemptTimeoutPolicy{ImageImportTimeout: defaultImageImportTimeout, ImportRetryAllowance: defaultImageImportRetryAllowance})
	b.SideEffect(enrootReplayNonce)
	return b
}

func enrootTargetAttemptArgs() command.ExecuteCommandArgs {
	paths := runPathsWithNonce("/tmp/container-tests", "ReplayId", enrootReplayRunID, enrootReplayNonce)
	return command.ExecuteCommandArgs{
		NodeID:  "node-1",
		Command: attemptScript,
		Environment: map[string]string{
			"MAESTRO_CONTAINER_IMAGE":                      "docker://registry.example/public/image:latest",
			"MAESTRO_CONTAINER_NAME":                       paths.containerName + "-attempt-1",
			"MAESTRO_CONTAINER_SQUASH_PATH":                paths.squashPath,
			"MAESTRO_CONTAINER_LOG_DIRECTORY":              paths.logDirectory + "/attempt-1",
			"MAESTRO_CONTAINER_TIMEOUT_SECONDS":            "60",
			"MAESTRO_CONTAINER_CLEANUP_TIMEOUT_SECONDS":    "10",
			"MAESTRO_CONTAINER_CLEANUP_KILL_AFTER_SECONDS": "10",
			"MAESTRO_CONTAINER_RUN_AS_ROOT":                "false",
			"MAESTRO_IMPORT_TIMEOUT_SECONDS":               "600",
			"MAESTRO_IMPORT_INITIAL_BACKOFF_SECONDS":       "60",
			"MAESTRO_IMPORT_MAX_DURATION_SECONDS":          "1200",
			"MAESTRO_CONTAINER_ENVIRONMENT_COUNT":          "0",
			"MAESTRO_CONTAINER_MOUNT_COUNT":                "0",
			"MAESTRO_CONTAINER_COMMAND_COUNT":              "1",
			"MAESTRO_CONTAINER_COMMAND_0":                  "/bin/check",
		},
		Timeout: 22 * time.Minute,
	}
}
