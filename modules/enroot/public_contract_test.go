// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestEnrootStarTypesGenerateDocumentation(t *testing.T) {
	module := &Module{}
	runtime := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithModule(ModuleName, module),
	))
	if _, err := scriptrt.GenerateModuleDocs(runtime, scriptrt.MarkdownDocGenerator()); err != nil {
		t.Fatalf("GenerateModuleDocs() error = %v", err)
	}
}

func TestEnrootRunStarlarkBinding(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		producerResultCommand(t, resultPayload{Result: ResultFail, Category: "INFRA_TEST", Message: "retryable workload failure", Retryable: true}, "start:failed:17"),
		completeOK,
		cleanupOK,
	}}
	module := mustNewTestModule(t, executor, nil)
	if err := executeEnrootStarlark(t, module, `
def main():
	return enroot.run(
		"node-1",
		"registry.example/public/image:latest",
		["/bin/check", "literal argument"],
		"1m",
        environment = {"VALUE": "literal value"},
        secret_environment = {"PRIVATE": "{secret:PRIVATE_VALUE}"},
        mounts = [{"source": "/host/data", "target": "/container/data", "read_only": True}],
		registry_username_secret = "{secret:REGISTRY_USERNAME}",
		registry_password_secret = "{secret:REGISTRY_PASSWORD}",
		run_as_root = True,
		maximum_attempts = 1,
		execution_maximum_attempts = 2,
		execution_retry_interval = "30s",
        output_root = "/tmp/container-tests",
    )
`); err != nil {
		t.Fatalf("enroot.run() error = %v", err)
	}
	if len(executor.commands) != 3 {
		t.Fatalf("ExecuteCommand() calls = %d, want two attempts then cleanup", len(executor.commands))
	}
	attemptEnvironment := executor.commands[0].Environment
	if attemptEnvironment["MAESTRO_CONTAINER_COMMAND_1"] != "literal argument" ||
		attemptEnvironment["MAESTRO_CONTAINER_ENVIRONMENT_0_NAME"] != "PRIVATE" ||
		attemptEnvironment["MAESTRO_CONTAINER_ENVIRONMENT_0_VALUE"] != "{secret:PRIVATE_VALUE}" ||
		attemptEnvironment["MAESTRO_CONTAINER_ENVIRONMENT_1_VALUE"] != "literal value" {
		t.Fatalf("enroot.run() command environment = %#v", attemptEnvironment)
	}
	if attemptEnvironment["MAESTRO_CONTAINER_MOUNT_0"] != "/host/data:/container/data:ro" {
		t.Fatalf("enroot.run() mount = %q", attemptEnvironment["MAESTRO_CONTAINER_MOUNT_0"])
	}
	if attemptEnvironment["MAESTRO_CONTAINER_RUN_AS_ROOT"] != "true" {
		t.Fatalf("enroot.run() run-as-root control = %q", attemptEnvironment["MAESTRO_CONTAINER_RUN_AS_ROOT"])
	}
	if attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_USER"] != "{secret:REGISTRY_USERNAME}" || attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_PASSWORD"] != "{secret:REGISTRY_PASSWORD}" {
		t.Fatalf("enroot.run() secret registry credentials = %#v", attemptEnvironment)
	}
}

func executeEnrootStarlark(t *testing.T, module *Module, contents string) error {
	t.Helper()
	modules := scriptrt.NewModules(scriptrt.WithModule(ModuleName, scriptrt.ModuleFunc(
		module.Doc(),
		func(session *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict {
			return module.ToStarDict(session, logger)
		},
		module.StarTypes()...,
	)))
	runtime := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)
	session, err := runtime.LoadScript(&scriptrt.Script{Name: "test.star", Contents: contents})
	if err != nil {
		t.Fatalf("LoadScript() error = %v", err)
	}
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		mainValue, getErr := session.GetGlobal("main")
		if getErr != nil {
			return getErr
		}
		mainFn, ok := mainValue.(*starlark.Function)
		if !ok {
			return fmt.Errorf("main has type %T, want *starlark.Function", mainValue)
		}
		_, executeErr := scriptrt.ExecuteFn(ctx, runtime, mainFn, nil)
		return executeErr
	})
	return environment.GetWorkflowError()
}

func TestEnrootRunStarlarkBindingSupportsLiteralRegistryUsername(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		completeOK,
		cleanupOK,
	}}
	err := executeEnrootStarlark(t, mustNewTestModule(t, executor, nil), `
def main():
    return enroot.run(
        "node-1",
        "registry.example/public/image:latest",
        ["/bin/check"],
        "1m",
        registry_password_secret = "{secret:REGISTRY_PASSWORD}",
        output_root = "/tmp/container-tests",
        registry_username = "literal-user",
    )
`)
	if err != nil {
		t.Fatalf("enroot.run() error = %v", err)
	}
	if len(executor.commands) == 0 {
		t.Fatal("enroot.run() dispatched no command")
	}
	attemptEnvironment := executor.commands[0].Environment
	if attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_USER"] != "literal-user" {
		t.Fatalf("enroot.run() registry username = %q, want literal value", attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_USER"])
	}
	if attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_PASSWORD"] != "{secret:REGISTRY_PASSWORD}" {
		t.Fatalf("enroot.run() registry password = %q, want secret placeholder", attemptEnvironment["MAESTRO_CONTAINER_REGISTRY_PASSWORD"])
	}
}

func TestEnrootRunStarlarkBindingValidatesLiteralRegistryCredentials(t *testing.T) {
	tests := []struct {
		name     string
		keywords string
		want     string
	}{
		{
			name: "literal and secret usernames are mutually exclusive",
			keywords: `
        registry_username = "literal-user",
        registry_username_secret = "{secret:REGISTRY_USERNAME}",
        registry_password_secret = "{secret:REGISTRY_PASSWORD}",`,
			want: "mutually exclusive",
		},
		{
			name: "literal username requires password",
			keywords: `
        registry_username = "literal-user",`,
			want: "password",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := executeEnrootStarlark(t, mustNewTestModule(t, &recordingCommandExecutor{}, nil), fmt.Sprintf(`
def main():
    return enroot.run(
        "node-1",
        "registry.example/public/image:latest",
        ["/bin/check"],
        "1m",
        output_root = "/tmp/container-tests",%s
    )
`, test.keywords))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("enroot.run() error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestRunDefaultsOutputRootForGoCallers(t *testing.T) {
	executor := &recordingCommandExecutor{results: []*command.ExecuteCommandResult{
		completeOK,
		cleanupOK,
	}}
	request := validRunRequest()
	request.OutputRoot = ""
	if _, err := runTestWorkflow(t, mustNewTestModule(t, executor, nil), request, nil); err != nil {
		t.Fatalf("Run() workflow error = %v", err)
	}
	if len(executor.commands) != 2 {
		t.Fatalf("ExecuteCommand() calls = %d, want attempt then cleanup", len(executor.commands))
	}
	squashPath := executor.commands[0].Environment["MAESTRO_CONTAINER_SQUASH_PATH"]
	if !strings.HasPrefix(squashPath, "/tmp/maestro-container-runs/run-") || !strings.HasSuffix(squashPath, "/image.sqsh") {
		t.Fatalf("squash path = %q, want default output root", squashPath)
	}
	logDirectory := executor.commands[0].Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"]
	if !strings.HasPrefix(logDirectory, "/tmp/maestro-container-runs/run-") || !strings.HasSuffix(logDirectory, "/logs/attempt-1") {
		t.Fatalf("log directory = %q, want default output root", logDirectory)
	}
}

func TestRunRejectsTimeoutBeyondExecutorBudgetBeforeExecution(t *testing.T) {
	executor := &recordingCommandExecutor{}
	request := validRunRequest()
	request.Timeout = maxAttemptCommandTimeout
	request.RetryPolicy.MaximumAttempts = 3
	_, err := runTestWorkflow(t, mustNewTestModule(t, executor, nil), request, nil)
	if err == nil || !strings.Contains(err.Error(), "executor limit") || strings.Contains(err.Error(), "container attempt") {
		t.Fatalf("Run() error = %v, want terminal validation error before attempts", err)
	}
	if len(executor.commands) != 0 {
		t.Fatalf("ExecuteCommand() calls = %d, want validation before execution", len(executor.commands))
	}
}
