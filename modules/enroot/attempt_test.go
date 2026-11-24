// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/workflow"
)

func TestAttemptCommandArgsPreservesOpaqueValuesAndMountOrder(t *testing.T) {
	module := &Module{imageImportTimeout: 20 * time.Minute, importRetryAllowance: 5 * time.Minute}
	request := validRunRequest()
	request.ImageRef = "registry.example:5000/public/image:latest"
	request.Command = []string{"/bin/check", "literal argument", "$(touch should-not-run)"}
	request.RunAsRoot = true
	request.Environment = map[string]string{"ZED": "last", "ALPHA": "first\n"}
	request.SecretEnvironment = map[string]SecretReference{
		"PRIVATE": {Placeholder: "{secret:PRIVATE_VALUE}"},
	}
	request.Mounts = []Mount{
		{Source: "/parent", Target: "/data"},
		{Source: "/child", Target: "/data/child", ReadOnly: true},
	}
	request.RegistryCredentials = &RegistryCredentials{
		Username: SecretReference{Placeholder: "{secret:USERNAME}"},
		Password: SecretReference{Placeholder: "{secret:PASSWORD}"},
	}
	args, err := module.attemptCommandArgs(request, runPaths{
		containerName: "maestro-0123456789abcdef",
		logDirectory:  "/tmp/runs/run-0123456789abcdef/logs",
		squashPath:    "/tmp/runs/run-0123456789abcdef/image.sqsh",
	}, 2, attemptPlan{protocolVersion: attemptTimeoutProtocolVersion, timeoutPolicy: attemptTimeoutPolicy{ImageImportTimeout: module.imageImportTimeout, ImportRetryAllowance: module.importRetryAllowance}})
	if err != nil {
		t.Fatalf("attemptCommandArgs() error = %v", err)
	}
	if args.Environment["MAESTRO_IMPORT_TIMEOUT_SECONDS"] != "1200" || args.Environment["MAESTRO_IMPORT_MAX_DURATION_SECONDS"] != "1500" {
		t.Fatalf("import budgets = %q/%q", args.Environment["MAESTRO_IMPORT_TIMEOUT_SECONDS"], args.Environment["MAESTRO_IMPORT_MAX_DURATION_SECONDS"])
	}
	if args.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"] != "/tmp/runs/run-0123456789abcdef/logs/attempt-2" {
		t.Fatalf("attempt log path = %q", args.Environment["MAESTRO_CONTAINER_LOG_DIRECTORY"])
	}
	gotCommand := []string{
		args.Environment["MAESTRO_CONTAINER_COMMAND_0"],
		args.Environment["MAESTRO_CONTAINER_COMMAND_1"],
		args.Environment["MAESTRO_CONTAINER_COMMAND_2"],
	}
	if !reflect.DeepEqual(gotCommand, request.Command) {
		t.Fatalf("command slots = %#v, want %#v", gotCommand, request.Command)
	}
	if args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_COUNT"] != "3" {
		t.Fatalf("environment count = %q, want 3", args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_COUNT"])
	}
	if args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_0_NAME"] != "ALPHA" ||
		args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_1_NAME"] != "PRIVATE" ||
		args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_1_VALUE"] != "{secret:PRIVATE_VALUE}" ||
		args.Environment["MAESTRO_CONTAINER_ENVIRONMENT_2_NAME"] != "ZED" {
		t.Fatalf("environment slots = %#v", args.Environment)
	}
	if args.Environment["MAESTRO_CONTAINER_MOUNT_0"] != "/parent:/data" || args.Environment["MAESTRO_CONTAINER_MOUNT_1"] != "/child:/data/child:ro" {
		t.Fatalf("mount order = %q, %q", args.Environment["MAESTRO_CONTAINER_MOUNT_0"], args.Environment["MAESTRO_CONTAINER_MOUNT_1"])
	}
	if args.Environment["MAESTRO_CONTAINER_REGISTRY_HOST"] != "registry.example" {
		t.Fatalf("registry host = %q", args.Environment["MAESTRO_CONTAINER_REGISTRY_HOST"])
	}
	if args.Environment["MAESTRO_CONTAINER_IMAGE"] != "docker://registry.example:5000/public/image:latest" {
		t.Fatalf("container image = %q, want registry port preserved", args.Environment["MAESTRO_CONTAINER_IMAGE"])
	}
	if args.Environment["MAESTRO_CONTAINER_RUN_AS_ROOT"] != "true" {
		t.Fatalf("run-as-root control = %q", args.Environment["MAESTRO_CONTAINER_RUN_AS_ROOT"])
	}
}

func TestAttemptCommandArgsRejectsLegacySecretEnvironment(t *testing.T) {
	t.Parallel()
	request := validRunRequest()
	request.SecretEnvironment = map[string]SecretReference{"PRIVATE": {Placeholder: "{secret:PRIVATE_VALUE}"}}
	module := &Module{}
	args, err := module.attemptCommandArgs(request, runPaths{}, 1, attemptPlan{
		protocolVersion: workflow.DefaultVersion,
		timeoutPolicy: attemptTimeoutPolicy{
			ImageImportTimeout: defaultImageImportTimeout, ImportRetryAllowance: defaultImageImportRetryAllowance,
		},
	})
	if err == nil || !strings.Contains(err.Error(), "secret environment requires") {
		t.Fatalf("legacy secret environment error = %v, want unsupported protocol", err)
	}
	if args.Command != "" || len(args.Environment) != 0 {
		t.Fatal("rejected legacy request produced dispatchable command arguments")
	}
}

func TestReducedAttemptTimeoutMatchesLegacyBoundary(t *testing.T) {
	tests := []struct {
		name           string
		commandTimeout time.Duration
		want           time.Duration
	}{
		{name: "short timeout uses ninety percent", commandTimeout: 5 * time.Minute, want: 4*time.Minute + 30*time.Second},
		{name: "ten minute threshold reserves one minute", commandTimeout: 10 * time.Minute, want: 9 * time.Minute},
		{name: "long timeout reserves one minute", commandTimeout: 20 * time.Minute, want: 19 * time.Minute},
		{name: "minimum command timeout remains positive", commandTimeout: time.Second, want: 900 * time.Millisecond},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := reducedAttemptTimeout(test.commandTimeout); got != test.want {
				t.Fatalf("reducedAttemptTimeout(%s) = %s, want %s", test.commandTimeout, got, test.want)
			}
		})
	}
}

func TestParseAndClassifyAttemptOutput(t *testing.T) {
	status, err := parseAttemptOutput("ignored output\n" + producerResultCommand(t, resultPayload{Result: ResultFail, Category: "caller_category", Message: "retryable workload failure", Retryable: true}, "start:failed:17").Stdout)
	if err != nil {
		t.Fatalf("parseAttemptOutput() error = %v", err)
	}
	result := classifyAttempt(status)
	if result.Result != ResultFail || result.Category != "caller_category" || !result.Retryable || result.ExitCode != 17 {
		t.Fatalf("classifyAttempt() = %#v", result)
	}
}

func TestClassifyAttemptDistinguishesOmittedAndZeroExitCode(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    int
	}{
		{name: "omitted uses process exit", payload: `{"result":"FAIL","category":"caller"}`, want: 17},
		{name: "explicit zero remains zero", payload: `{"result":"FAIL","category":"caller","exit_code":0}`, want: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := classifyAttempt(attemptStatus{
				phase:          "start",
				reason:         "failed",
				exitCode:       17,
				resultsJSON:    []byte(test.payload),
				resultsPresent: true,
			})
			if result.ExitCode != test.want {
				t.Fatalf("classifyAttempt() exit code = %d, want %d", result.ExitCode, test.want)
			}
		})
	}
}

func TestClassifyAttemptRejectsInvalidResultMetadata(t *testing.T) {
	tests := []struct {
		name     string
		category string
		exitCode int
		want     string
	}{
		{name: "oversized category", category: strings.Repeat("x", maxResultCategoryBytes+1), exitCode: 1, want: "category"},
		{name: "invalid category token", category: "caller category", exitCode: 1, want: "category"},
		{name: "negative exit code", category: "caller_category", exitCode: -1, want: "exit code"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			exitCode := test.exitCode
			payload, err := json.Marshal(resultPayload{
				Result:   ResultFail,
				Category: test.category,
				ExitCode: &exitCode,
			})
			if err != nil {
				t.Fatal(err)
			}
			result := classifyAttempt(attemptStatus{
				phase:          "start",
				reason:         "failed",
				exitCode:       17,
				resultsJSON:    payload,
				resultsPresent: true,
			})
			if result.Result != ResultFail || result.Category != CategoryResult || !strings.Contains(result.Message, test.want) || result.ExitCode != 17 {
				t.Fatalf("classifyAttempt() = %#v, want result metadata failure containing %q", result, test.want)
			}
		})
	}
}

func TestClassifyAttemptRetryEligibility(t *testing.T) {
	status := func(phase, reason string, exitCode int) attemptStatus {
		return attemptStatus{phase: phase, reason: reason, exitCode: exitCode}
	}
	tests := []struct {
		name          string
		status        attemptStatus
		categories    []string
		wantSource    ResultSource
		wantCategory  string
		wantRetryable bool
		wantExecution bool
		wantOuter     bool
	}{
		{name: "producer success records producer source", status: attemptStatus{phase: "complete", reason: "ok", resultsPresent: true, resultsJSON: []byte(`{"result":"PASS","category":"test"}`)}, wantCategory: "test", wantSource: ResultSourceProducer},
		{
			name:          "producer result retains inner and outer eligibility",
			status:        attemptStatus{phase: "start", reason: "failed", exitCode: 17, resultsJSON: []byte(`{"result":"FAIL","category":"caller","retryable":true}`), resultsPresent: true},
			categories:    []string{"caller"},
			wantCategory:  "caller",
			wantSource:    ResultSourceProducer,
			wantRetryable: true,
			wantExecution: true,
			wantOuter:     true,
		},
		{name: "import failure is eligible when selected", status: status("import", "failed", 65), categories: []string{CategoryImageImport}, wantSource: ResultSourceRuntime, wantCategory: CategoryImageImport, wantRetryable: true, wantOuter: true},
		{name: "eligible import failure is terminal when unselected", status: status("import", "failed", 65), categories: []string{CategoryTimeout}, wantSource: ResultSourceRuntime, wantCategory: CategoryImageImport, wantRetryable: true},
		{name: "import timeout is eligible when selected", status: status("import", "timeout", 124), categories: []string{CategoryTimeout}, wantSource: ResultSourceRuntime, wantCategory: CategoryTimeout, wantRetryable: true, wantOuter: true},
		{name: "create failure is eligible when selected", status: status("create", "failed", 34), categories: []string{CategoryContainerCreate}, wantSource: ResultSourceRuntime, wantCategory: CategoryContainerCreate, wantRetryable: true, wantOuter: true},
		{name: "create timeout is eligible when selected", status: status("create", "timeout", 124), categories: []string{CategoryTimeout}, wantSource: ResultSourceRuntime, wantCategory: CategoryTimeout, wantRetryable: true, wantOuter: true},
		{name: "killed create is eligible when selected", status: status("create", "killed", 137), categories: []string{CategoryContainerCreate}, wantSource: ResultSourceRuntime, wantCategory: CategoryContainerCreate, wantRetryable: true, wantOuter: true},
		{name: "start timeout is eligible when selected", status: status("start", "timeout", 124), categories: []string{CategoryTimeout}, wantSource: ResultSourceRuntime, wantCategory: CategoryTimeout, wantRetryable: true, wantOuter: true},
		{name: "not found remains terminal when selected", status: status("import", "not_found", 44), categories: []string{CategoryImageImport}, wantSource: ResultSourceRuntime, wantCategory: CategoryImageImport},
		{name: "killed import remains terminal when selected", status: status("import", "killed", 137), categories: []string{CategoryImageImport}, wantSource: ResultSourceRuntime, wantCategory: CategoryImageImport},
		{name: "ordinary execution failure remains terminal when selected", status: status("start", "failed", 17), categories: []string{CategoryExecution}, wantSource: ResultSourceRuntime, wantCategory: CategoryExecution},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := classifyAttempt(test.status)
			if result.Source != test.wantSource || result.Category != test.wantCategory || result.Retryable != test.wantRetryable {
				t.Fatalf("classifyAttempt() = %#v, want category %q retryable %t", result, test.wantCategory, test.wantRetryable)
			}
			if got := shouldRetryExecution(result); got != test.wantExecution {
				t.Fatalf("shouldRetryExecution() = %t, want %t", got, test.wantExecution)
			}
			if got := shouldRetry(result, RetryPolicy{RetryableCategories: test.categories}); got != test.wantOuter {
				t.Fatalf("shouldRetry() = %t, want %t", got, test.wantOuter)
			}
		})
	}
}

func TestParseAttemptOutputFailsClosed(t *testing.T) {
	tests := []struct {
		name   string
		stdout string
		want   string
	}{
		{name: "missing", stdout: "ordinary output", want: "no status"},
		{name: "duplicate status", stdout: statusPrefix + "complete:ok:0\n" + statusPrefix + "complete:ok:0\n", want: "duplicate status"},
		{name: "unknown phase", stdout: statusPrefix + "other:ok:0\n", want: "unknown status phase"},
		{name: "invalid base64", stdout: statusPrefix + "complete:ok:0\n" + resultsPrefix + "%%%\n", want: "invalid result payload"},
		{name: "duplicate result", stdout: statusPrefix + "complete:ok:0\n" + resultsPrefix + "\n" + resultsErrorPrefix + "too_large\n", want: "duplicate result"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseAttemptOutput(test.stdout)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("parseAttemptOutput() error = %v, want containing %q", err, test.want)
			}
		})
	}
}

func TestAttemptCommandArgsCapsProtocolDeadline(t *testing.T) {
	module := &Module{}
	args, err := module.attemptCommandArgs(validRunRequest(), runPaths{}, 1, attemptPlan{
		protocolVersion: attemptTimeoutProtocolVersion, commandTimeoutLimit: 5 * time.Minute,
		timeoutPolicy: attemptTimeoutPolicy{ImageImportTimeout: defaultImageImportTimeout, ImportRetryAllowance: defaultImageImportRetryAllowance},
	})
	if err != nil {
		t.Fatal(err)
	}
	if args.Timeout != 5*time.Minute || args.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"] != "270" {
		t.Fatalf("timeout = %s, inner attempt = %q, want 5m/270", args.Timeout, args.Environment["MAESTRO_CONTAINER_ATTEMPT_TIMEOUT_SECONDS"])
	}
}

func TestShouldRetryMatchesCallerSelectedCategories(t *testing.T) {
	tests := []struct {
		name       string
		result     RunResult
		categories []string
		want       bool
	}{
		{name: "prefix", result: RunResult{Result: ResultFail, Category: "INFRA_TEST", Retryable: true}, categories: []string{"INFRA_*"}, want: true},
		{name: "exact", result: RunResult{Result: ResultFail, Category: "EUD", Retryable: true}, categories: []string{"EUD"}, want: true},
		{name: "all", result: RunResult{Result: ResultFail, Category: "EUD", Retryable: true}, categories: []string{"*"}, want: true},
		{name: "unselected", result: RunResult{Result: ResultFail, Category: "EUD", Retryable: true}, categories: []string{"INFRA_*"}},
		{name: "producer declined", result: RunResult{Result: ResultFail, Category: "INFRA_TEST"}, categories: []string{"INFRA_*"}},
		{name: "pass", result: RunResult{Result: ResultPass, Category: "INFRA_TEST", Retryable: true}, categories: []string{"INFRA_*"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			policy := RetryPolicy{RetryableCategories: test.categories}
			if got := shouldRetry(test.result, policy); got != test.want {
				t.Fatalf("shouldRetry(%#v, %#v) = %t, want %t", test.result, policy, got, test.want)
			}
		})
	}
}

func TestNextRetryDelayCapsOverflow(t *testing.T) {
	const maximumDuration = time.Duration(1<<63 - 1)
	tests := []struct {
		name   string
		delay  time.Duration
		factor float64
		want   time.Duration
	}{
		{name: "ordinary", delay: 2 * time.Second, factor: 1.5, want: 3 * time.Second},
		{name: "overflow", delay: maximumDuration/2 + 1, factor: 2, want: maximumDuration},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := nextRetryDelay(test.delay, test.factor); got != test.want {
				t.Fatalf("nextRetryDelay(%s, %g) = %s, want %s", test.delay, test.factor, got, test.want)
			}
		})
	}
}
