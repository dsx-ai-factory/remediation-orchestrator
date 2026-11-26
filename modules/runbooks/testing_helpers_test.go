// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

const testSnstPrologScript = "sudo /opt/example/prolog.sh"

type fakeFlags struct {
	enabled bool
	err     error
	names   []string
}

func (f *fakeFlags) IsEnabled(_ workflow.Context, name string) (bool, error) {
	f.names = append(f.names, name)
	return f.enabled, f.err
}

func (f *fakeFlags) IsEnabledGlobally(context.Context, string) (bool, error) { return f.enabled, f.err }
func (f *fakeFlags) PollUntilFlagDisabled(workflow.Context, string) error    { return f.err }

type fakeEnrootRunner struct {
	result   enroot.RunResult
	err      error
	onRun    func(enroot.RunRequest)
	requests []enroot.RunRequest
}

func (r *fakeEnrootRunner) Run(_ workflow.Context, request enroot.RunRequest) (enroot.RunResult, error) {
	r.requests = append(r.requests, request)
	if r.onRun != nil {
		r.onRun(request)
	}
	return r.result, r.err
}

var passRun = enroot.RunResult{Result: enroot.ResultPass, Source: enroot.ResultSourceProducer, Category: "SNST", Message: "recorded pass"}

type workflowOption func(*testsuite.TestWorkflowEnvironment)

func pinVersion(changeID string, v workflow.Version) workflowOption {
	return func(env *testsuite.TestWorkflowEnvironment) {
		env.OnGetVersion(changeID, workflow.DefaultVersion, 1).Return(v)
	}
}

func withSnapshotConverter(dc converter.DataConverter) workflowOption {
	return func(env *testsuite.TestWorkflowEnvironment) { env.SetDataConverter(dc) }
}

func runWorkflow[T any](t *testing.T, fn func(workflow.Context) (T, error), opts ...workflowOption) (T, error) {
	t.Helper()
	suite := testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	for _, opt := range opts {
		opt(env)
	}
	env.ExecuteWorkflow(fn)
	var result T
	if err := env.GetWorkflowError(); err != nil {
		return result, err
	}
	err := env.GetWorkflowResult(&result)
	return result, err
}

type moduleOption func(*Module)

func newTestModule(opts ...moduleOption) *Module {
	m := &Module{
		command:                   &mockCommandModule{result: &command.ExecuteCommandResult{}},
		nvssvtProfile:             "profile-default",
		snstPrologScript:          testSnstPrologScript,
		featureFlags:              &fakeFlags{enabled: true},
		screenTestContainerConfig: customScreenTestContainerConfig(),
		createDirectoryImpl:       createDirectoryOK,
		validateHostPresentImpl:   hostPresentOK,
		wfrunExecImpl:             legacyPass,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

func createDirectoryOK(workflow.Context, *Module, *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
	return &CreateDirectoryResult{}, nil
}

func hostPresentOK(workflow.Context, *Module, *validateHostPresentArgs) (*validateHostPresentResult, error) {
	return &validateHostPresentResult{}, nil
}

func legacyPass(workflow.Context, *Module, *wfrunExecArgs) (*wfrunExecResult, error) {
	return &wfrunExecResult{resultsReport: &report.Report{Result: "PASS", Category: "SNST", Message: "complete"}}, nil
}
func withEnroot(r enrootRunner) moduleOption { return func(m *Module) { m.enroot = r } }
func withModuleFlags(f featureflags.FeatureFlagGetter) moduleOption {
	return func(m *Module) { m.featureFlags = f }
}

func withContainerConfig(c *ScreenTestContainerConfig) moduleOption {
	return func(m *Module) { m.screenTestContainerConfig = c }
}

func withCommand(c command.CommandExecutor) moduleOption { return func(m *Module) { m.command = c } }

func withLegacyCounter(calls *int) moduleOption {
	return func(m *Module) {
		m.wfrunExecImpl = func(ctx workflow.Context, m *Module, args *wfrunExecArgs) (*wfrunExecResult, error) {
			*calls++
			return legacyPass(ctx, m, args)
		}
	}
}

func withRealValidationChain() moduleOption {
	return func(m *Module) {
		m.validateHostPresentImpl = validateHostPresentImpl
		m.singleNodeValidationImpl = singleNodeValidationImpl
		m.snstValidationAfterHostValidationImpl = snstValidationAfterHostValidationImpl
		m.snstTestAfterHostValidationImpl = snstTestAfterHostValidationImpl
		m.nvssvtTestImpl = nvssvtTest
		m.nvssvtValidationImpl = nvssvtValidationImpl
		m.nvssvtValidationAfterHostValidationImpl = nvssvtValidationAfterHostValidationImpl
		m.nvssvtTestAfterHostValidationImpl = nvssvtTestAfterHostValidation
		m.testSuiteGb200Impl = testSuiteGb200Impl
		m.testSuiteGb200AfterHostValidationImpl = testSuiteGb200AfterHostValidationImpl
		m.testSuiteHealthValidationImpl = testSuiteHealthValidationImpl
		m.healthCheckImpl = func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
			return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
		}
	}
}

func withReplayActivities(live bool) moduleOption {
	return func(m *Module) {
		m.command = &replayCommandExecutor{}
		m.featureFlags = &replayFeatureFlags{liveEnabled: live}
		m.createDirectoryImpl = replayCreateDirectory
	}
}

var testImage = &ImageConfig{Host: "registry.example.test", Org: "public", Team: "tests", Name: "snst", Tag: "1"}

func testClusterConfig(opts ...func(*ClusterConfig)) *ClusterConfig {
	c := &ClusterConfig{MellanoxVisibleDevices: "0,1", SnstConfigFile: "snst.yaml", ScreenTestImage: testImage}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

func withClusterFlags(flags ...string) func(*ClusterConfig) {
	return func(c *ClusterConfig) { c.FeatureFlags = flags }
}

func withDevices(devices string) func(*ClusterConfig) {
	return func(c *ClusterConfig) { c.MellanoxVisibleDevices = devices }
}

func withNvssvtTests(tests ...string) func(*ClusterConfig) {
	return func(c *ClusterConfig) { c.NvssvtTests = tests }
}

func withProfile(profile string) func(*ClusterConfig) {
	return func(c *ClusterConfig) { c.NvssvtProfile = profile }
}

func customScreenTestContainerConfig() *ScreenTestContainerConfig {
	return &ScreenTestContainerConfig{
		RegistryUsernameSecret: "CUSTOM_USERNAME", RegistryPasswordSecret: "CUSTOM_PASSWORD",
		OverrideEndpointSecret: "CUSTOM_ENDPOINT", OverrideRegionSecret: "CUSTOM_REGION", OverrideBucketSecret: "CUSTOM_BUCKET",
		OverrideAccessIdentitySecret: "CUSTOM_IDENTITY", OverrideSecretCredentialSecret: "CUSTOM_CREDENTIAL",
	}
}

func registryOnlyScreenTestContainerConfig() *ScreenTestContainerConfig {
	return &ScreenTestContainerConfig{RegistryUsernameSecret: "CUSTOM_USERNAME", RegistryPasswordSecret: "CUSTOM_PASSWORD"}
}

func wantOverrideSecrets() map[string]enroot.SecretReference {
	return map[string]enroot.SecretReference{
		"SCREEN_TEST_OVERRIDE_ENDPOINT":          {Placeholder: "{secret:CUSTOM_ENDPOINT}"},
		"SCREEN_TEST_OVERRIDE_REGION":            {Placeholder: "{secret:CUSTOM_REGION}"},
		"SCREEN_TEST_OVERRIDE_BUCKET":            {Placeholder: "{secret:CUSTOM_BUCKET}"},
		"SCREEN_TEST_OVERRIDE_ACCESS_IDENTITY":   {Placeholder: "{secret:CUSTOM_IDENTITY}"},
		"SCREEN_TEST_OVERRIDE_SECRET_CREDENTIAL": {Placeholder: "{secret:CUSTOM_CREDENTIAL}"},
	}
}

func wantRegistryCredentials() *enroot.RegistryCredentials {
	return &enroot.RegistryCredentials{Username: enroot.SecretReference{Placeholder: "{secret:CUSTOM_USERNAME}"}, Password: enroot.SecretReference{Placeholder: "{secret:CUSTOM_PASSWORD}"}}
}

func assertNoLegacyLeak(t *testing.T, request enroot.RunRequest) {
	t.Helper()
	for key := range request.Environment {
		if strings.HasPrefix(key, "WFRUN_") {
			t.Errorf("legacy environment key %q", key)
		}
	}
	for key := range request.SecretEnvironment {
		if strings.HasPrefix(key, "WFRUN_") {
			t.Errorf("legacy secret environment key %q", key)
		}
	}
	if request.OutputRoot != "" {
		t.Errorf("legacy output root = %q", request.OutputRoot)
	}
}

func wantPublicOutput(kind TestOutputType) func(*Results) error {
	return func(result *Results) error {
		if !result.Success || len(result.TestOutputs) != 1 || result.TestOutputs[0].ResultType != kind {
			return fmt.Errorf("public result = %#v, want successful %s output", result, kind)
		}
		var r report.Report
		if err := json.Unmarshal(result.TestOutputs[0].Result, &r); err != nil {
			return err
		}
		if r.Result != "PASS" {
			return fmt.Errorf("report = %#v, want PASS", r)
		}
		return nil
	}
}

func publicBindingCall(t *testing.T, module *Module, binding string, config *ClusterConfig) func(workflow.Context) (any, error) {
	t.Helper()
	logger := slogt.New(t)
	runtime := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(scriptrt.WithModule("runbooks", module)))
	value, err := module.ToStarDict(nil, logger)[binding].ToStarValue(runtime, binding)
	if err != nil {
		t.Fatal(err)
	}
	callable, ok := value.(starlark.Callable)
	if !ok {
		t.Fatalf("public %s value = %T, want callable", binding, value)
	}
	configValue, err := scriptrt.MakeStarValue("test cluster configuration", config).ToStarValue(runtime, "cluster_config")
	if err != nil {
		t.Fatal(err)
	}
	return func(ctx workflow.Context) (any, error) {
		thread := &starlark.Thread{Name: "public-runbook-test"}
		scriptrt.WithTemporalThreadModifier(ctx)(thread)
		value, err := starlark.Call(thread, callable, starlark.Tuple{configValue, starlark.String("node-1")}, nil)
		if err != nil {
			return nil, fmt.Errorf("calling runbooks.%s: %w", binding, err)
		}
		return scriptrt.FromStarValue(value)
	}
}

type screenTestSnapshotConverter struct {
	converter.DataConverter
	mu        sync.Mutex
	snapshots []string
}

func (c *screenTestSnapshotConverter) ToPayload(value interface{}) (*commonpb.Payload, error) {
	payload, err := c.DataConverter.ToPayload(value)
	if _, ok := value.(screenTestContainerSnapshot); ok && err == nil {
		c.mu.Lock()
		c.snapshots = append(c.snapshots, string(payload.Data))
		c.mu.Unlock()
	}
	return payload, err
}

func (c *screenTestSnapshotConverter) ToPayloads(values ...interface{}) (*commonpb.Payloads, error) {
	payloads := &commonpb.Payloads{}
	for _, value := range values {
		payload, err := c.ToPayload(value)
		if err != nil {
			return nil, err
		}
		payloads.Payloads = append(payloads.Payloads, payload)
	}
	return payloads, nil
}

const (
	snstReplayWorkflowName        = "snst-versioned-leaf-replay"
	snstPublicWorkflowName        = "single-node-validation-public-replay"
	snstReplayTaskQueue           = "snst-versioned-leaf-replay"
	snstReplayFeatureActivityName = "snst-replay/feature-flag"
	snstReplayCreateActivityName  = "snst-replay/create-directory"
	snstReplayCommandActivityName = "snst-replay/command"
)

var replayActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: time.Minute,
	RetryPolicy:         &temporal.RetryPolicy{InitialInterval: time.Second, BackoffCoefficient: 2, MaximumInterval: 100 * time.Second, MaximumAttempts: 1},
}

type replayFeatureFlags struct {
	liveEnabled bool
}

func (flags *replayFeatureFlags) IsEnabled(ctx workflow.Context, flagName string) (bool, error) {
	ctx = workflow.WithActivityOptions(ctx, replayActivityOptions)
	var enabled bool
	if err := workflow.ExecuteActivity(ctx, snstReplayFeatureActivityName, flagName).Get(ctx, &enabled); err != nil {
		return false, err
	}
	if enabled == flags.liveEnabled {
		return false, fmt.Errorf("replay fixture did not exercise feature flag drift")
	}
	return enabled, nil
}

func (*replayFeatureFlags) IsEnabledGlobally(context.Context, string) (bool, error) {
	return false, fmt.Errorf("unexpected global feature flag lookup")
}

func (*replayFeatureFlags) PollUntilFlagDisabled(workflow.Context, string) error {
	return fmt.Errorf("unexpected feature flag poll")
}

type replayCommandExecutor struct{}

func (*replayCommandExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	ctx = workflow.WithActivityOptions(ctx, replayActivityOptions)
	var result command.ExecuteCommandResult
	if err := workflow.ExecuteActivity(ctx, snstReplayCommandActivityName, args).Get(ctx, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

func (*replayCommandExecutor) WaitForResponse(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return nil, fmt.Errorf("unexpected WaitForResponse call")
}

type snstReplayCreateArgs struct {
	NodeID  string
	DirPath string
}

func replayCreateDirectory(ctx workflow.Context, _ *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
	ctx = workflow.WithActivityOptions(ctx, replayActivityOptions)
	var result CreateDirectoryResult
	err := workflow.ExecuteActivity(ctx, snstReplayCreateActivityName, snstReplayCreateArgs{
		NodeID: string(args.nodeID), DirPath: args.dirPath,
	}).Get(ctx, &result)
	return &result, err
}

func replayRecordedPolicy(timeout time.Duration) enroot.RetryPolicy {
	return enroot.RetryPolicy{MaximumAttempts: 3, InitialInterval: 15 * time.Minute, BackoffFactor: 2, RetryableCategories: []string{"INFRA_*"}, Execution: enroot.ExecutionRetryPolicy{MaximumAttempts: 4, Interval: 30 * time.Second, GroupTimeout: timeout}}
}

func snstReplayCreateInput() snstReplayCreateArgs {
	return snstReplayCreateArgs{NodeID: "node-1", DirPath: "/tmp/wfrun_snst_"}
}

func snstReplayValidateInput() command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{NodeID: "node-1", Command: "echo test"}
}

func snstReplayPrologInput() command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{
		NodeID: "node-1", Command: "bash", Args: []string{"-c", testSnstPrologScript}, Timeout: 2 * time.Minute,
	}
}

func snstReplayCleanupInput() command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{NodeID: "node-1", Command: "sudo", Args: []string{"rm", "-rf", "/tmp/wfrun_snst_"}}
}
