// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/historytest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestRunSingleNodeContainerAfterHostValidationRejectsInvalidInputsBeforeEnroot(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		missingRunner bool
		args          *singleNodeContainerArgs
		wantError     string
	}{
		{
			name: "missing runner", missingRunner: true,
			args: &singleNodeContainerArgs{config: &ClusterConfig{}}, wantError: "enroot module is required",
		},
		{
			name: "missing arguments", wantError: "single-node container config is required",
		},
		{
			name: "missing config", args: &singleNodeContainerArgs{}, wantError: "single-node container config is required",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			module := newTestModule(withEnroot(&fakeEnrootRunner{}))
			if test.missingRunner {
				module.enroot = nil
			}
			if err := validateSingleNodeContainerArgs(module, test.args); err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("runSingleNodeContainerAfterHostValidationImpl() error = %v, want %q", err, test.wantError)
			}
		})
	}
}

func TestRunSingleNodeContainerPreservesRetryAndFinalReportSemantics(t *testing.T) {
	runner := &fakeEnrootRunner{result: enroot.RunResult{
		Result:    enroot.ResultFail,
		Source:    enroot.ResultSourceProducer,
		Category:  enroot.CategoryExecution,
		Message:   "last producer report",
		ExitCode:  7,
		Retryable: false,
		LogUpload: enroot.LogUploadResult{Attempted: true, Message: "container log upload failed"},
		Attempts: []enroot.Attempt{
			{Number: 1, Group: 1, Execution: 1, Result: enroot.ResultFail, Source: enroot.ResultSourceProducer, Category: "INFRA_TEST", Message: "old group", Retryable: true},
			{Number: 5, Group: 2, Execution: 1, Result: enroot.ResultFail, Source: enroot.ResultSourceRuntime, Category: enroot.CategoryTransport, Message: "transport failure", Retryable: true},
			{Number: 6, Group: 2, Execution: 2, Result: enroot.ResultFail, Source: enroot.ResultSourceProducer, Category: "INFRA_TEST", Message: "retry", Retryable: true},
			{Number: 7, Group: 2, Execution: 3, Result: enroot.ResultFail, Source: enroot.ResultSourceProducer, Category: enroot.CategoryExecution, Message: "last producer report", Retryable: false},
		},
	}}
	module := newTestModule(withEnroot(runner))
	args := &singleNodeContainerArgs{
		config:      &ClusterConfig{},
		nodeID:      NodeID("node-1"),
		imageRef:    "registry.example/public/image:latest",
		command:     []string{"/bin/check", "--mode", "quick"},
		timeout:     75 * time.Minute,
		environment: map[string]string{"HOME": "/work"},
		mounts:      []enroot.Mount{{Source: "/tmp/work", Target: "/work"}},
		runAsRoot:   true,
	}

	got, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
		return runSingleNodeContainerAfterHostValidationImpl(ctx, module, args)
	})
	if err != nil {
		t.Fatalf("runSingleNodeContainer() workflow error = %v", err)
	}
	if len(runner.requests) != 1 {
		t.Fatalf("enroot Run() calls = %d, want 1", len(runner.requests))
	}
	request := runner.requests[0]
	want := enroot.RunRequest{NodeID: "node-1", ImageRef: "registry.example/public/image:latest", Command: []string{"/bin/check", "--mode", "quick"}, Timeout: 75 * time.Minute, Environment: map[string]string{"HOME": "/work"}, Mounts: []enroot.Mount{{Source: "/tmp/work", Target: "/work"}}, RunAsRoot: true, RetryPolicy: replayRecordedPolicy(args.timeout)}
	want.LogUploadPrefix = request.LogUploadPrefix
	if !reflect.DeepEqual(request, want) {
		t.Fatalf("Enroot request = %#v, want %#v", request, want)
	}
	if got.Result != "FAIL" || got.Category != enroot.CategoryExecution || got.Message != "last producer report" || got.ExitCode != 7 || got.Retryable {
		t.Fatalf("result report = %#v, want last producer top-level fields", got)
	}
	if len(got.Attempts) != 2 || got.Attempts[0].Attempt != 0 || got.Attempts[1].Attempt != 1 {
		t.Fatalf("result report attempts = %#v, want zero-based diagnostics from final group", got.Attempts)
	}
	for _, message := range []string{"", "container execution failed"} {
		t.Run("runtime/"+message, func(t *testing.T) {
			runner := &fakeEnrootRunner{result: enroot.RunResult{Source: enroot.ResultSourceRuntime, Message: message}}
			_, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
				return runSingleNodeContainerAfterHostValidationImpl(ctx, newTestModule(withEnroot(runner)), args)
			})
			want := message
			if want == "" {
				want = "single-node container returned no producer report"
			}
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("runtime error = %v, want %q", err, want)
			}
		})
	}
}

func TestSnstTestEnrootPreservesProducerAndRuntimeBoundaries(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		runner      *fakeEnrootRunner
		cleanupErr  error
		wantSuccess bool
		wantReport  *report.Report
	}{
		{
			name: "producer PASS remains a successful report",
			runner: &fakeEnrootRunner{result: enroot.RunResult{
				Result: enroot.ResultPass, Source: enroot.ResultSourceProducer, Category: "SNST", Message: "complete", ExitCode: 0,
			}},
			cleanupErr:  errors.New("cleanup unavailable"),
			wantSuccess: true,
			wantReport:  &report.Report{Result: "PASS", Category: "SNST", Message: "complete", ExitCode: 0, Schema: ResultsSchemaVersion},
		},
		{
			name: "ordinary producer FAIL remains an unhealthy report",
			runner: &fakeEnrootRunner{result: enroot.RunResult{
				Result: enroot.ResultFail, Source: enroot.ResultSourceProducer, Category: "test", Message: "validation failed", ExitCode: 1,
			}},
			wantReport: &report.Report{Result: "FAIL", Category: "test", Message: "validation failed", ExitCode: 1, Schema: ResultsSchemaVersion},
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			cleanupCalls := 0
			legacyCalls := 0
			module := newTestModule(withEnroot(test.runner), withLegacyCounter(&legacyCalls), withCommand(&mockCommandModule{executeCommandFunc: func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				cleanupCalls++
				return &command.ExecuteCommandResult{}, test.cleanupErr
			}}))
			result, err := runWorkflow(t, func(ctx workflow.Context) (*SnstTestResult, error) {
				return snstTestAfterHostValidationImpl(ctx, module, &SnstTestArgs{
					config: testClusterConfig(), nodeID: "node-1", testName: SnstTestNccl,
					timeout: 75 * time.Minute, imageConfig: testImage,
				})
			})
			if err != nil {
				t.Fatal(err)
			}
			if result.Results == nil || result.Results.Success != test.wantSuccess {
				t.Errorf("SNST summary = %#v, want success %t", result.Results, test.wantSuccess)
			}
			if !reflect.DeepEqual(reportWire(result.ResultsReport), reportWire(report.NewReport(*test.wantReport))) {
				t.Errorf("SNST report = %#v, want %#v", result.ResultsReport, test.wantReport)
			}
			if legacyCalls != 0 {
				t.Errorf("legacy calls = %d, want zero", legacyCalls)
			}
			if cleanupCalls != 1 {
				t.Errorf("cleanup calls = %d, want 1", cleanupCalls)
			}
		})
	}
}

func TestSnstEnrootRestoresWritableHomeAfterRuntimeHooks(t *testing.T) {
	runner := &fakeEnrootRunner{result: passRun}
	module := newTestModule(withEnroot(runner))
	if _, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
		return snstLeaf.run(ctx, module, snstLeaf.config(), SnstTestNccl)
	}); err != nil {
		t.Fatal(err)
	}
	if len(runner.requests) != 1 {
		t.Fatalf("Enroot requests = %d, want one", len(runner.requests))
	}
	request := runner.requests[0]
	workload := slices.Index(request.Command, "/opt/screen_test/screen.py")
	if workload < 0 {
		t.Fatal("SNST command does not invoke the ScreenTest workload")
	}
	// Replace only the image-owned executable; exercise the actual launch prefix
	// after the standard home hook has overwritten the pre-hook environment.
	probe := append([]string(nil), request.Command[:workload]...)
	probe = append(probe, "/bin/sh", "-c", `printf '%s\n' "$HOME" "$TRITON_CACHE_DIR"; printf '<%s>\n' "$@"`, "snst-probe")
	probe = append(probe, request.Command[workload+1:]...)
	cmd := exec.Command(probe[0], probe[1:]...)
	cmd.Env = []string{"TRITON_CACHE_DIR=/inherited-cache"}
	for name, value := range request.Environment {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	cmd.Env = append(cmd.Env, "HOME=/hook-home")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("SNST workload probe failed: %v\n%s", err, output)
	}
	want := "/wfrun_tmp\n/wfrun_tmp/.triton\n<snst>\n<--test>\n<single_node_nccl>\n<--config>\n</opt/screen_test_framework/snst.yaml>\n"
	if string(output) != want {
		t.Fatalf("SNST workload environment and arguments = %q, want %q", output, want)
	}
}

func TestSingleNodeValidationComposesSnstAndNvssvtThroughOneEnrootProducerSeam(t *testing.T) {
	t.Parallel()
	var events []string
	flags := &fakeFlags{enabled: true}
	runner := &fakeEnrootRunner{result: passRun, onRun: func(enroot.RunRequest) { events = append(events, "enroot") }}
	module := newTestModule(withRealValidationChain(), withEnroot(runner), withModuleFlags(flags),
		withCommand(&mockCommandModule{executeCommandFunc: func(_ workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			switch args.Command {
			case "echo test":
				events = append(events, "validate")
			case "bash":
				events = append(events, "prolog")
			case "sudo":
				events = append(events, "cleanup")
			default:
				return nil, fmt.Errorf("unexpected command %q", args.Command)
			}
			return &command.ExecuteCommandResult{}, nil
		}}),
	)
	module.createDirectoryImpl = func(workflow.Context, *Module, *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
		events = append(events, "mkdir")
		return &CreateDirectoryResult{}, nil
	}
	config := testClusterConfig(withClusterFlags(FeatureFlagSnstEnabled, FeatureFlagSnstNemotron, FeatureFlagNvssvt), withNvssvtTests("nccl"), withProfile("profile-a"))
	var testID TestID
	result, err := runWorkflow(t, func(ctx workflow.Context) (*SingleNodeValidationResult, error) {
		ctx, testID = withTestID(ctx, "single_node_validation")
		return singleNodeValidationImpl(ctx, module, &SingleNodeValidationArgs{config: config, nodeID: "node-1", failFast: true, performSnst: true})
	}, pinVersion(snstEnrootChangeID, 1), pinVersion(nvssvtEnrootChangeID, 1), pinVersion("gb200_healthcheck_decoupling", 1))
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.Healthy {
		t.Fatalf("composed result = %#v, want healthy", result)
	}
	var gotResultTypes []TestOutputType
	for _, output := range result.TestOutputs {
		gotResultTypes = append(gotResultTypes, output.ResultType)
	}
	wantResultTypes := []TestOutputType{TestOutputType(SnstTestNemotron), TestOutputType("nccl")}
	if !reflect.DeepEqual(gotResultTypes, wantResultTypes) {
		t.Errorf("output order = %#v, want %#v", gotResultTypes, wantResultTypes)
	}
	wantEvents := []string{"validate", "prolog", "mkdir", "enroot", "cleanup", "enroot"}
	if !reflect.DeepEqual(events, wantEvents) {
		t.Errorf("events = %#v, want %#v", events, wantEvents)
	}
	if !reflect.DeepEqual(flags.names, []string{snstEnrootFeatureFlag, nvssvtEnrootFeatureFlag}) {
		t.Errorf("flag lookups = %#v", flags.names)
	}
	if len(runner.requests) != 2 {
		t.Fatalf("Enroot requests = %d, want 2", len(runner.requests))
	}
	for _, request := range runner.requests {
		if !strings.HasPrefix(request.LogUploadPrefix, "artifacts/runs/"+string(testID)+"/enroot-") {
			t.Errorf("leaf log upload prefix %q lost validation ID %q", request.LogUploadPrefix, testID)
		}
	}
	if runner.requests[0].LogUploadPrefix == runner.requests[1].LogUploadPrefix {
		t.Error("SNST and NVSSVT share a log upload destination")
	}
}

func TestPublicNvssvtSuiteBindingsValidateHostBeforeEnroot(t *testing.T) {
	for _, binding := range []string{"test_suite_gb200", "test_suite_nccl_eud"} {
		t.Run(binding, func(t *testing.T) {
			for _, row := range []struct {
				name                string
				hostErr             error
				wantHosts, wantRuns int
				wantEvents          []string
			}{
				{"unavailable host starts no Enroot work", errors.New("node is unavailable"), 1, 0, []string{"host"}},
				{"available host validates before each NVSSVT leaf", nil, 2, 2, []string{"host", "enroot", "host", "enroot"}},
			} {
				t.Run(row.name, func(t *testing.T) {
					hostCalls := 0
					var events []string
					runner := &fakeEnrootRunner{result: passRun, onRun: func(enroot.RunRequest) { events = append(events, "enroot") }}
					module := newTestModule(withRealValidationChain(), withEnroot(runner))
					module.validateHostPresentImpl = func(workflow.Context, *Module, *validateHostPresentArgs) (*validateHostPresentResult, error) {
						hostCalls++
						events = append(events, "host")
						if row.hostErr != nil {
							return nil, row.hostErr
						}
						return &validateHostPresentResult{}, nil
					}
					config := testClusterConfig(withClusterFlags(FeatureFlagNvssvt), withNvssvtTests("nccl", "cublas"), withProfile("profile-a"))
					_, err := runWorkflow(t, publicBindingCall(t, module, binding, config), pinVersion("gb200_healthcheck_decoupling", 1))
					if row.hostErr != nil {
						if err == nil || !strings.Contains(err.Error(), row.hostErr.Error()) {
							t.Fatalf("public error = %v, want host error", err)
						}
					} else if err != nil {
						t.Fatal(err)
					}
					if hostCalls != row.wantHosts || len(runner.requests) != row.wantRuns {
						t.Errorf("host/Enroot calls = %d/%d, want %d/%d", hostCalls, len(runner.requests), row.wantHosts, row.wantRuns)
					}
					if !reflect.DeepEqual(events, row.wantEvents) {
						t.Errorf("events = %#v, want %#v", events, row.wantEvents)
					}
				})
			}
		})
	}
}

func TestRunSingleNodeContainerUsesDistinctLogUploadPrefixes(t *testing.T) {
	for _, withValidationID := range []bool{false, true} {
		t.Run(fmt.Sprintf("validation_id_%t", withValidationID), func(t *testing.T) {
			runner := &fakeEnrootRunner{result: enroot.RunResult{
				Result: enroot.ResultPass, Source: enroot.ResultSourceProducer,
			}}
			module := newTestModule(withEnroot(runner))
			suite := &testsuite.WorkflowTestSuite{}
			environment := suite.NewTestWorkflowEnvironment()
			var wantRoot string
			environment.ExecuteWorkflow(func(ctx workflow.Context) error {
				group := workflow.GetInfo(ctx).WorkflowExecution.RunID
				if withValidationID {
					var testID TestID
					ctx, testID = withTestID(ctx, "single-node-validation")
					group = string(testID)
				}
				wantRoot = "artifacts/runs/" + group + "/enroot-"
				for range 2 {
					if _, err := runSingleNodeContainerAfterHostValidationImpl(ctx, module, &singleNodeContainerArgs{
						config: &ClusterConfig{}, nodeID: "node-1",
						imageRef: "registry.example/public/image:latest", command: []string{"/bin/check"}, timeout: time.Minute,
					}); err != nil {
						return err
					}
				}
				return nil
			})
			if err := environment.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if len(runner.requests) != 2 {
				t.Fatalf("enroot Run() calls = %d, want 2", len(runner.requests))
			}
			for _, request := range runner.requests {
				if !strings.HasPrefix(request.LogUploadPrefix, wantRoot) || len(request.LogUploadPrefix) == len(wantRoot) {
					t.Errorf("LogUploadPrefix = %q, want unique invocation under %q", request.LogUploadPrefix, wantRoot)
				}
			}
			if runner.requests[0].LogUploadPrefix == runner.requests[1].LogUploadPrefix {
				t.Error("repeated invocations share a log upload destination")
			}
		})
	}
}

func TestRunSingleNodeContainerReplaysLogUploadPrefixes(t *testing.T) {
	const workflowName = "single-node-container-log-prefix-replay"
	ids := []string{"first-recorded-id", "second-recorded-id"}
	b := historytest.New(t, workflowName, "log-prefix-replay", historytest.WithOriginalRunID("recorded-run"))
	for _, id := range ids {
		b.SideEffect(enroot.RetryPolicy{MaximumAttempts: 1})
		b.SideEffect(id)
	}
	historytest.Replay(t, b.Build(), workflowName, func(ctx workflow.Context) error {
		runner := &fakeEnrootRunner{result: enroot.RunResult{Result: enroot.ResultPass, Source: enroot.ResultSourceProducer}}
		for i, id := range ids {
			_, err := runSingleNodeContainerAfterHostValidationImpl(ctx, newTestModule(withEnroot(runner)), &singleNodeContainerArgs{
				config: &ClusterConfig{}, nodeID: "node-1",
				imageRef: "registry.example/public/image:latest", command: []string{"/bin/check"}, timeout: time.Minute,
			})
			if err != nil {
				return err
			}
			if want := "artifacts/runs/recorded-run/enroot-" + id; runner.requests[i].LogUploadPrefix != want {
				return fmt.Errorf("replayed prefix = %q, want %q", runner.requests[i].LogUploadPrefix, want)
			}
		}
		return nil
	})
}
