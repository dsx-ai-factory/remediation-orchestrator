// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"reflect"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

func TestParseUninterruptibleProcessIDs(t *testing.T) {
	t.Parallel()

	runParserTests(t, []parserTestCase[string, []string]{
		{name: "no processes", input: "", want: nil},
		{name: "only sleeping and running", input: "Ss 1\nS 22\nR+ 33\n", want: nil},
		{name: "state D and D with flags", input: "Ss 1\nD 300\nDs 12\nD< 77\n", want: []string{"12", "300", "77"}},
		{name: "duplicates collapse", input: "D 5\nD 5\n", want: []string{"5"}},
		{name: "extra field", input: "D 5 extra\n", wantErr: true},
		{name: "non numeric pid", input: "D abc\n", wantErr: true},
	}, parseUninterruptibleProcessIDs)
}

func TestParseRootDiskUsedPercent(t *testing.T) {
	t.Parallel()

	runParserTests(t, []parserTestCase[string, int]{
		{name: "normal", input: "Use%\n 42%\n", want: 42},
		{name: "full", input: "Use%\n100%\n", want: 100},
		{name: "missing header", input: " 42%\n", wantErr: true},
		{name: "over 100", input: "Use%\n101%\n", wantErr: true},
		{name: "not a percent", input: "Use%\nfull\n", wantErr: true},
		{name: "extra lines", input: "Use%\n42%\n43%\n", wantErr: true},
	}, parseRootDiskUsedPercent)
}

func TestParseGPUComputeProcessIDs(t *testing.T) {
	t.Parallel()

	runParserTests(t, []parserTestCase[string, []string]{
		{name: "empty", input: "", want: nil},
		{name: "blank lines", input: "\n\n", want: nil},
		{name: "two processes", input: "1234\n5678\n", want: []string{"1234", "5678"}},
		{name: "not a pid", input: "No devices were found\n", wantErr: true},
	}, parseGPUComputeProcessIDs)
}

func TestIntersectSorted(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		a, b []string
		want []string
	}{
		{name: "disjoint", a: []string{"1", "2"}, b: []string{"3"}, want: nil},
		{name: "overlap", a: []string{"1", "2", "3"}, b: []string{"2", "3", "4"}, want: []string{"2", "3"}},
		{name: "empty", a: nil, b: []string{"1"}, want: nil},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := intersectSorted(test.a, test.b); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("intersectSorted() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func killTaskPS(nodeID string) commandtest.MockExecuteCommandArgs {
	return commandtest.NewMockExecuteCommandArgs(directTriageCommand(nodeID, "ps", "-eo", "stat=,pid="))
}

func killTaskGPU(nodeID string) commandtest.MockExecuteCommandArgs {
	return commandtest.NewMockExecuteCommandArgs(directTriageCommand(
		nodeID, "nvidia-smi", "--query-compute-apps=pid", "--format=csv,noheader"))
}

func killTaskDF(nodeID string) commandtest.MockExecuteCommandArgs {
	return commandtest.NewMockExecuteCommandArgs(directTriageCommand(nodeID, "df", "--output=pcent", "/"))
}

func executeTriageKillTask(
	t *testing.T,
	module *Module,
) (*TriageKillTaskResult, error) {
	t.Helper()
	if module.validateHostPresentImpl == nil {
		module.validateHostPresentImpl = func(
			workflow.Context,
			*Module,
			*validateHostPresentArgs,
		) (*validateHostPresentResult, error) {
			return &validateHostPresentResult{}, nil
		}
	}
	return executeTriageWorkflow(t,
		func(ctx workflow.Context) (*TriageKillTaskResult, error) {
			return triageKillTask(ctx, module, &TriageKillTaskArgs{
				config: &ClusterConfig{},
				nodeID: "node-1",
			})
		},
	)
}

func healthCheckResult(result string) func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
	return func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
		return &HealthCheckResult{Results: &ResultsReport{Result: result}}, nil
	}
}

func TestTriageKillTaskClearsCleanNode(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID):  {ibResponse("Ss 1\nS 22\n")},
		killTaskGPU(nodeID): {ibResponse("")},
		killTaskDF(nodeID):  {ibResponse("Use%\n 41%\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.Healthy || result.Reason != "" {
		t.Fatalf("triageKillTask() = %#v, want cleared", result)
	}
	if got, want := executor.GetExecuteCommandCallCount(), 3; got != want {
		t.Fatalf("ExecuteCommand() calls = %d, want %d", got, want)
	}
}

func TestTriageKillTaskIgnoresTransientUninterruptibleProcess(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID):  {ibResponse("Ss 1\nD 300\n"), ibResponse("Ss 1\nS 300\n")},
		killTaskGPU(nodeID): {ibResponse("")},
		killTaskDF(nodeID):  {ibResponse("Use%\n 41%\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.Healthy {
		t.Fatalf("triageKillTask() = %#v, want cleared", result)
	}
	if got, want := executor.GetExecuteCommandCallCount(), 4; got != want {
		t.Fatalf("ExecuteCommand() calls = %d, want %d", got, want)
	}
}

func TestTriageKillTaskDoesNotClearPersistentUninterruptibleProcess(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID): {ibResponse("D 300\nD 301\n"), ibResponse("D 300\nS 301\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Healthy {
		t.Fatalf("triageKillTask() = %#v, want not cleared", result)
	}
	if want := "1 process(es) stuck in uninterruptible sleep"; result.Reason != want {
		t.Fatalf("Reason = %q, want %q", result.Reason, want)
	}
	// Stops after the second process sample; nothing else is inspected.
	if got, want := executor.GetExecuteCommandCallCount(), 2; got != want {
		t.Fatalf("ExecuteCommand() calls = %d, want %d", got, want)
	}
}

func TestTriageKillTaskDoesNotClearWhenGPUIsHeld(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID):  {ibResponse("Ss 1\n")},
		killTaskGPU(nodeID): {ibResponse("4242\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Healthy || result.Reason != "1 process(es) still hold a GPU" {
		t.Fatalf("triageKillTask() = %#v, want not cleared for held GPU", result)
	}
}

func TestTriageKillTaskDoesNotClearWhenRootDiskIsNearlyFull(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID):  {ibResponse("Ss 1\n")},
		killTaskGPU(nodeID): {ibResponse("")},
		killTaskDF(nodeID):  {ibResponse("Use%\n 95%\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Healthy || result.Reason != "root filesystem is 95% full" {
		t.Fatalf("triageKillTask() = %#v, want not cleared for full disk", result)
	}
}

func TestTriageKillTaskDoesNotClearWhenHealthCheckFails(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID):  {ibResponse("Ss 1\n")},
		killTaskGPU(nodeID): {ibResponse("")},
		killTaskDF(nodeID):  {ibResponse("Use%\n 41%\n")},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("FAIL")}

	result, err := executeTriageKillTask(t, module)
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || result.Healthy || result.Reason != "health check did not pass" {
		t.Fatalf("triageKillTask() = %#v, want not cleared for failed health check", result)
	}
}

func TestTriageKillTaskReturnsErrorWhenSSHFails(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	transportErr := errors.New("node.example: connection refused")
	executor := commandtest.NewSequentialMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
		killTaskPS(nodeID): {{Error: transportErr}},
	})
	module := &Module{ssh: executor, healthCheckImpl: healthCheckResult("PASS")}

	_, err := executeTriageKillTask(t, module)
	assertTriageError(t, err,
		"list processes: SSH command failed: node.example: connection refused",
		transportErr)
}

func TestTriageKillTaskRejectsInvalidArguments(t *testing.T) {
	t.Parallel()

	module := &Module{}
	tests := []struct {
		name string
		args *TriageKillTaskArgs
		want string
	}{
		{name: "nil args", args: nil, want: "arguments cannot be nil"},
		{name: "empty node", args: &TriageKillTaskArgs{config: &ClusterConfig{}}, want: "invalid node ID"},
		{name: "nil config", args: &TriageKillTaskArgs{nodeID: "node-1"}, want: "invalid config"},
		{name: "no ssh", args: &TriageKillTaskArgs{config: &ClusterConfig{}, nodeID: "node-1"}, want: "SSH module is required for kill task triage"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := executeTriageWorkflow(t, func(ctx workflow.Context) (*TriageKillTaskResult, error) {
				return triageKillTask(ctx, module, test.args)
			})
			assertTriageError(t, err, test.want, nil)
		})
	}
}
