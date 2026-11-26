// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/historytest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

type leafPath int

const (
	legacyPath leafPath = iota
	enrootPath
	enrootFailedPath
	noPath
)

type enrootLeaf struct {
	name, changeID, flagName       string
	legacyWorkload, enrootWorkload string
	timeout                        time.Duration
	publicOutput                   TestOutputType
	config                         func() *ClusterConfig
	run                            func(workflow.Context, *Module, *ClusterConfig, string) (*report.Report, error)
	prep                           map[leafPath]int
	wantWfrun                      func(*ClusterConfig, string, string) *wfrunExecArgs
	wantEnroot                     func(*ClusterConfig, *ScreenTestContainerConfig, string, string) enroot.RunRequest
	wantCleanup                    func(string) *command.ExecuteCommandArgs
	recordPublic                   func(*historytest.Builder)
	recordLeaf                     func(*historytest.Builder, bool, bool, *ScreenTestContainerConfig)
}

var snstLeaf = enrootLeaf{
	name: "snst", changeID: snstEnrootChangeID, flagName: snstEnrootFeatureFlag, timeout: 75 * time.Minute,
	publicOutput:   TestOutputType(SnstTestNemotron),
	legacyWorkload: "single_node_nccl", enrootWorkload: "single_node_nemotron",
	config: func() *ClusterConfig {
		return testClusterConfig(withClusterFlags(FeatureFlagSnstEnabled, FeatureFlagSnstNemotron))
	},
	run: func(ctx workflow.Context, m *Module, c *ClusterConfig, workload string) (*report.Report, error) {
		result, err := snstTestAfterHostValidationImpl(ctx, m, &SnstTestArgs{config: c, nodeID: "node-1", testName: workload, timeout: 75 * time.Minute, imageConfig: testImage})
		if err != nil {
			return nil, err
		}
		if result.Results == nil || !result.Results.Success {
			return nil, fmt.Errorf("SNST result = %#v, want success", result)
		}
		return result.ResultsReport, nil
	},
	prep: map[leafPath]int{legacyPath: 2, enrootPath: 2, enrootFailedPath: 2, noPath: 0},
	wantWfrun: func(c *ClusterConfig, dir, workload string) *wfrunExecArgs {
		return &wfrunExecArgs{config: c, nodeID: "node-1", options: WfrunOptions{
			Image:   "docker://registry.example.test/public/tests/snst:1",
			Command: fmt.Sprintf("export HOME=/wfrun_tmp && export TRITON_CACHE_DIR=/wfrun_tmp/.triton && /opt/screen_test/screen.py snst --test %s --config /opt/screen_test_framework/snst.yaml", workload),
			Name:    "SNST_" + workload, Timeout: 75 * time.Minute, WithSudo: true,
			EnvironmentVars: map[string]string{"CLUSTER_ID": "", "MELLANOX_VISIBLE_DEVICES": c.MellanoxVisibleDevices},
			Mounts:          []string{dir + ":/wfrun_tmp"},
			AdditionalArgs:  []string{"-use-env-vars", "WFRUN_AWS_ACCESS_KEY_ID,WFRUN_AWS_SECRET_ACCESS_KEY,WFRUN_AWS_S3_ENDPOINT,WFRUN_BUCKET_REGION"},
		}}
	},
	wantEnroot: func(c *ClusterConfig, cc *ScreenTestContainerConfig, dir, workload string) enroot.RunRequest {
		devices := c.MellanoxVisibleDevices
		if devices == "" {
			devices = "none"
		}
		env := map[string]string{"MELLANOX_VISIBLE_DEVICES": devices}
		secrets := wantOverrideSecrets()
		if cc.OverrideEndpointSecret == "" {
			env["SCREEN_TEST_OVERRIDE_MODE"] = "disabled"
			secrets = nil
		}
		return enroot.RunRequest{
			NodeID: "node-1", ImageRef: "docker://registry.example.test/public/tests/snst:1",
			Command:     []string{"/usr/bin/env", "HOME=/wfrun_tmp", "TRITON_CACHE_DIR=/wfrun_tmp/.triton", "/opt/screen_test/screen.py", "snst", "--test", workload, "--config", "/opt/screen_test_framework/snst.yaml"},
			Environment: env, SecretEnvironment: secrets, RegistryCredentials: wantRegistryCredentials(),
			Mounts: []enroot.Mount{{Source: dir, Target: "/wfrun_tmp"}}, RunAsRoot: true,
			Timeout: 75 * time.Minute, RetryPolicy: replayRecordedPolicy(75 * time.Minute),
		}
	},
	wantCleanup: func(dir string) *command.ExecuteCommandArgs {
		return &command.ExecuteCommandArgs{NodeID: "node-1", Command: "sudo", Args: []string{"rm", "-rf", dir}}
	},
	recordPublic: func(b *historytest.Builder) {
		b.Activity(snstReplayCommandActivityName, snstReplayValidateInput(), command.ExecuteCommandResult{})
		b.Activity(snstReplayCommandActivityName, snstReplayPrologInput(), command.ExecuteCommandResult{})
	},
	recordLeaf: func(b *historytest.Builder, enabled, _ bool, cc *ScreenTestContainerConfig) {
		if enabled {
			b.SideEffect(screenTestContainerSnapshot{Config: cc})
		}
		b.Activity(snstReplayCreateActivityName, snstReplayCreateInput(), CreateDirectoryResult{})
		if enabled {
			b.SideEffect(replayRecordedPolicy(75 * time.Minute))
			b.SideEffect("recorded-upload-id")
		}
		b.Activity(snstReplayCommandActivityName, snstReplayCleanupInput(), command.ExecuteCommandResult{})
	},
}

var nvssvtLeaf = enrootLeaf{
	name: "nvssvt", changeID: nvssvtEnrootChangeID, flagName: nvssvtEnrootFeatureFlag, timeout: 20 * time.Minute,
	publicOutput: TestOutputType("nccl"), legacyWorkload: "nccl", enrootWorkload: "nccl",
	config: func() *ClusterConfig {
		return testClusterConfig(withClusterFlags(FeatureFlagNvssvt), withNvssvtTests("nccl"), withProfile("profile-a"))
	},
	run: func(ctx workflow.Context, m *Module, c *ClusterConfig, workload string) (*report.Report, error) {
		result, err := nvssvtTest(ctx, m, &NvssvtTestArgs{config: c, nodeID: "node-1", test: workload})
		if err != nil {
			return nil, err
		}
		if result.ResultsReport == nil || result.ResultsReport.Result != "PASS" {
			return nil, fmt.Errorf("NVSSVT result = %#v, want PASS report", result)
		}
		return result.ResultsReport, nil
	},
	prep: map[leafPath]int{legacyPath: 0, enrootPath: 1, enrootFailedPath: 1, noPath: 0},
	wantWfrun: func(c *ClusterConfig, _, workload string) *wfrunExecArgs {
		return &wfrunExecArgs{config: c, nodeID: "node-1", options: WfrunOptions{
			Name: "nvssvt_" + workload, Image: "docker://registry.example.test/public/tests/snst:1",
			Command:  fmt.Sprintf("/opt/screen_test/screen.py --debug nvssvt --test %s --profile profile-a", workload),
			WithSudo: true, Timeout: 20 * time.Minute,
			AdditionalArgs:  []string{"-use-env-vars", BucketEnvVars},
			EnvironmentVars: map[string]string{"MELLANOX_VISIBLE_DEVICES": c.MellanoxVisibleDevices},
		}}
	},
	wantEnroot: func(c *ClusterConfig, cc *ScreenTestContainerConfig, _, workload string) enroot.RunRequest {
		profile := c.NvssvtProfile
		if profile == "" {
			profile = "profile-default"
		}
		var env map[string]string
		if c.MellanoxVisibleDevices != "" {
			env = map[string]string{"MELLANOX_VISIBLE_DEVICES": c.MellanoxVisibleDevices}
		}
		secrets := wantOverrideSecrets()
		if cc.OverrideEndpointSecret == "" {
			if env == nil {
				env = make(map[string]string)
			}
			env["SCREEN_TEST_OVERRIDE_MODE"] = "disabled"
			secrets = nil
		}
		return enroot.RunRequest{
			NodeID: "node-1", ImageRef: "docker://registry.example.test/public/tests/snst:1",
			Command:     []string{"/opt/screen_test/screen.py", "--debug", "nvssvt", "--test", workload, "--profile", profile},
			Environment: env, SecretEnvironment: secrets, RegistryCredentials: wantRegistryCredentials(),
			RunAsRoot: true, Timeout: 20 * time.Minute, RetryPolicy: replayRecordedPolicy(20 * time.Minute),
		}
	},
	recordPublic: func(b *historytest.Builder) {
		b.Activity(snstReplayCommandActivityName, snstReplayValidateInput(), command.ExecuteCommandResult{})
	},
	recordLeaf: func(b *historytest.Builder, enabled, checked bool, cc *ScreenTestContainerConfig) {
		if enabled {
			b.SideEffect(screenTestContainerSnapshot{Config: cc})
			if checked {
				b.Activity(snstReplayCommandActivityName, snstReplayValidateInput(), command.ExecuteCommandResult{})
			}
			b.SideEffect(replayRecordedPolicy(20 * time.Minute))
			b.SideEffect("recorded-upload-id")
		}
	},
}

var enrootLeaves = []enrootLeaf{snstLeaf, nvssvtLeaf}

func leafPreparation(m *Module) (*string, *[]command.ExecuteCommandArgs) {
	var dir string
	var commands []command.ExecuteCommandArgs
	m.createDirectoryImpl = func(_ workflow.Context, _ *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
		dir = args.dirPath
		return &CreateDirectoryResult{}, nil
	}
	m.command = &mockCommandModule{executeCommandFunc: func(_ workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		commands = append(commands, args)
		return &command.ExecuteCommandResult{}, nil
	}}
	m.validateHostPresentImpl = func(_ workflow.Context, m *Module, _ *validateHostPresentArgs) (*validateHostPresentResult, error) {
		commands = append(commands, snstReplayValidateInput())
		// A checked leaf must capture its references before the host check can cause drift.
		m.screenTestContainerConfig = nil
		return &validateHostPresentResult{}, nil
	}
	return &dir, &commands
}

func assertLeafCleanup(t *testing.T, leaf enrootLeaf, dir string, commands []command.ExecuteCommandArgs) {
	t.Helper()
	if leaf.wantCleanup == nil {
		return
	}
	if dir == "" {
		t.Fatal("leaf did not create writable directory")
	}
	want := []command.ExecuteCommandArgs{*leaf.wantCleanup(dir)}
	if !reflect.DeepEqual(commands, want) {
		t.Errorf("cleanup = %#v, want %#v", commands, want)
	}
}

func TestEnrootLeafLegacyRequestContract(t *testing.T) {
	for _, leaf := range enrootLeaves {
		t.Run(leaf.name, func(t *testing.T) {
			m := newTestModule()
			dir, commands := leafPreparation(m)
			var got *wfrunExecArgs
			m.wfrunExecImpl = func(ctx workflow.Context, m *Module, args *wfrunExecArgs) (*wfrunExecResult, error) {
				got = args
				return legacyPass(ctx, m, args)
			}
			c := leaf.config()
			c.MellanoxVisibleDevices = "2,3"
			result, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
				return leaf.run(ctx, m, c, leaf.legacyWorkload)
			}, pinVersion(leaf.changeID, workflow.DefaultVersion))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(reportWire(result), reportWire(&report.Report{Result: "PASS", Category: "SNST", Message: "complete"})) {
				t.Fatalf("legacy report = %#v, want intact report", result)
			}
			if want := leaf.wantWfrun(c, *dir, leaf.legacyWorkload); !reflect.DeepEqual(got, want) {
				t.Errorf("legacy request = %#v, want %#v", got, want)
			}
			assertLeafCleanup(t, leaf, *dir, *commands)
		})
	}
}

func TestEnrootLeafEnrootRequestContract(t *testing.T) {
	for _, leaf := range enrootLeaves {
		t.Run(leaf.name, func(t *testing.T) {
			for _, row := range []struct {
				name, devices string
				config        *ScreenTestContainerConfig
			}{
				{"full overrides", "2,3", customScreenTestContainerConfig()},
				{"registry only", "0,1", registryOnlyScreenTestContainerConfig()},
				{"defaults", "", customScreenTestContainerConfig()},
			} {
				t.Run(row.name, func(t *testing.T) {
					runner := &fakeEnrootRunner{result: passRun}
					legacyCalls := 0
					m := newTestModule(withEnroot(runner), withContainerConfig(row.config), withLegacyCounter(&legacyCalls))
					dir, commands := leafPreparation(m)
					c := leaf.config()
					c.MellanoxVisibleDevices = row.devices
					if row.name == "defaults" {
						c.NvssvtProfile = ""
					}
					_, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
						return leaf.run(ctx, m, c, leaf.enrootWorkload)
					})
					if err != nil {
						t.Fatal(err)
					}
					if legacyCalls != 0 || len(runner.requests) != 1 {
						t.Fatalf("legacy/Enroot calls = %d/%d", legacyCalls, len(runner.requests))
					}
					want := leaf.wantEnroot(c, row.config, *dir, leaf.enrootWorkload)
					want.LogUploadPrefix = runner.requests[0].LogUploadPrefix
					if !strings.HasPrefix(want.LogUploadPrefix, "artifacts/runs/default-test-run-id/enroot-") {
						t.Errorf("unexpected log upload prefix %q", want.LogUploadPrefix)
					}
					if !reflect.DeepEqual(runner.requests[0], want) {
						t.Errorf("Enroot request = %#v, want %#v", runner.requests[0], want)
					}
					prepCalls := len(*commands)
					if *dir != "" {
						prepCalls++
					}
					if prepCalls != leaf.prep[enrootPath] {
						t.Errorf("unexpected leaf preparation")
					}
					assertNoLegacyLeak(t, runner.requests[0])
					assertLeafCleanup(t, leaf, *dir, *commands)
				})
			}
		})
	}
}

func TestEnrootLeafRouting(t *testing.T) {
	for _, leaf := range enrootLeaves {
		t.Run(leaf.name, func(t *testing.T) {
			for _, row := range []struct {
				name                                   string
				preMarker, flag, runner, missingConfig bool
				flagErr, runErr                        error
				path                                   leafPath
				wantSnapshots, wantFlagCalls           int
				wantError                              string
				wantTyped                              bool
			}{
				{name: "pre-marker keeps legacy wfrun", preMarker: true, flag: true, path: legacyPath},
				{name: "recorded flag off keeps legacy wfrun", path: legacyPath, wantFlagCalls: 1},
				{name: "feature flag query error does not fall back", flagErr: errors.New("feature flag unavailable"), path: noPath, wantFlagCalls: 1, wantError: "checking " + strings.ToUpper(leaf.name) + " Enroot feature flag"},
				{name: "recorded flag on without runner does not fall back", flag: true, path: noPath, wantFlagCalls: 1, wantError: "enroot module is required"},
				{name: "recorded flag on uses Enroot", flag: true, runner: true, path: enrootPath, wantSnapshots: 1, wantFlagCalls: 1},
				{name: "missing config stops before preparation", flag: true, runner: true, missingConfig: true, path: noPath, wantSnapshots: 1, wantFlagCalls: 1, wantError: "screen_test_container"},
				{name: "missing secret preserves typed failure", flag: true, runner: true, path: enrootFailedPath, wantSnapshots: 1, wantFlagCalls: 1, runErr: temporal.NewNonRetryableApplicationError("secret unavailable", command.SecretNotFoundErrorType, nil), wantError: "secret unavailable", wantTyped: true},
			} {
				t.Run(row.name, func(t *testing.T) {
					flags := &fakeFlags{enabled: row.flag, err: row.flagErr}
					runner := &fakeEnrootRunner{result: passRun, err: row.runErr}
					legacyCalls, prepCalls := 0, 0
					m := newTestModule(withModuleFlags(flags), withLegacyCounter(&legacyCalls), withCommand(&mockCommandModule{executeCommandFunc: func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						prepCalls++
						return &command.ExecuteCommandResult{}, nil
					}}))
					m.createDirectoryImpl = func(workflow.Context, *Module, *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
						prepCalls++
						return &CreateDirectoryResult{}, nil
					}
					m.validateHostPresentImpl = func(workflow.Context, *Module, *validateHostPresentArgs) (*validateHostPresentResult, error) {
						prepCalls++
						return &validateHostPresentResult{}, nil
					}
					if row.path == legacyPath {
						m.screenTestContainerConfig = nil
					}
					if row.runner {
						m.enroot = runner
					}
					if row.missingConfig {
						m.screenTestContainerConfig = nil
					}
					dc := &screenTestSnapshotConverter{DataConverter: converter.GetDefaultDataConverter()}
					opts := []workflowOption{withSnapshotConverter(dc)}
					if row.preMarker {
						opts = append(opts, pinVersion(leaf.changeID, workflow.DefaultVersion))
					}
					typed := false
					_, err := runWorkflow(t, func(ctx workflow.Context) (*report.Report, error) {
						r, err := leaf.run(ctx, m, leaf.config(), leaf.legacyWorkload)
						typed = command.IsSecretNotFoundError(err)
						return r, err
					}, opts...)
					if row.wantError != "" {
						if err == nil || !strings.Contains(err.Error(), row.wantError) {
							t.Fatalf("error = %v, want %q", err, row.wantError)
						}
					} else if err != nil {
						t.Fatal(err)
					}
					if typed != row.wantTyped {
						t.Errorf("typed missing-secret error = %t, want %t", typed, row.wantTyped)
					}
					if prepCalls != leaf.prep[row.path] || len(dc.snapshots) != row.wantSnapshots {
						t.Errorf("preparation/snapshots = %d/%d, want %d/%d", prepCalls, len(dc.snapshots), leaf.prep[row.path], row.wantSnapshots)
					}
					if len(flags.names) != row.wantFlagCalls || (row.wantFlagCalls == 1 && flags.names[0] != leaf.flagName) {
						t.Errorf("flag calls = %v", flags.names)
					}
					wantLegacy, wantEnroot := 0, 0
					if row.path == legacyPath {
						wantLegacy = 1
					}
					if row.path == enrootPath || row.path == enrootFailedPath {
						wantEnroot = 1
					}
					if legacyCalls != wantLegacy || len(runner.requests) != wantEnroot {
						t.Errorf("legacy/Enroot calls = %d/%d, want %d/%d", legacyCalls, len(runner.requests), wantLegacy, wantEnroot)
					}
				})
			}
		})
	}
}

func TestEnrootLeafReplayMatrix(t *testing.T) {
	for _, leaf := range enrootLeaves {
		t.Run(leaf.name, func(t *testing.T) {
			rows := []struct {
				name                                  string
				public, marker, enabled, registryOnly bool
				binding                               string
			}{
				{name: "leaf/pre-marker"},
				{name: "leaf/off", marker: true},
				{name: "leaf/on", marker: true, enabled: true},
				{name: "public/pre-marker", public: true},
				{name: "public/off", public: true, marker: true},
				{name: "public/on", public: true, marker: true, enabled: true},
				{name: "public/registry-only", public: true, marker: true, enabled: true, registryOnly: true},
			}
			if leaf.name == "nvssvt" {
				for i, name := range []string{"pre-marker", "recorded flag off", "recorded full overrides", "recorded registry only"} {
					rows[i+3].name = name
				}
				rows = append(rows, struct {
					name                                  string
					public, marker, enabled, registryOnly bool
					binding                               string
				}{name: "standalone snapshot before host", public: true, marker: true, enabled: true, binding: "test_suite_nccl_eud"})
			}
			for _, row := range rows {
				t.Run(row.name, func(t *testing.T) {
					binding := row.binding
					if row.public && binding == "" {
						binding = "single_node_validation"
					}
					workflowName := leaf.name + "-replay-" + binding
					b := historytest.New(t, workflowName, snstReplayTaskQueue)
					if binding == "single_node_validation" {
						leaf.recordPublic(b)
					}
					if row.marker {
						b.Version(leaf.changeID, 1)
						b.Activity(snstReplayFeatureActivityName, leaf.flagName, row.enabled)
					}
					cc := customScreenTestContainerConfig()
					if row.registryOnly {
						cc = registryOnlyScreenTestContainerConfig()
					}
					leaf.recordLeaf(b, row.enabled, binding != "single_node_validation", cc)
					runner := &fakeEnrootRunner{result: passRun}
					legacyCalls := 0
					m := newTestModule(withRealValidationChain(), withReplayActivities(!row.enabled), withEnroot(runner), withLegacyCounter(&legacyCalls), withContainerConfig(&ScreenTestContainerConfig{OverrideEndpointSecret: "invalid/live-private-value"}))
					c := leaf.config()
					c.WfrunRetryMaxAttempts, c.WfrunRetryInitialDelay = 1, "1ms"
					if row.public {
						call := publicBindingCall(t, m, binding, c)
						historytest.Replay(t, b.Build(), workflowName, func(ctx workflow.Context) error {
							info, started := workflow.GetInfo(ctx), workflow.Now(ctx)
							value, err := call(ctx)
							if err != nil {
								return err
							}
							result, ok := value.(*Results)
							if !ok {
								return fmt.Errorf("public result type = %T", value)
							}
							wantID := TestID(fmt.Sprintf("%s/%d-%s", info.WorkflowExecution.RunID, started.UnixMilli(), binding))
							if result.TestID != wantID {
								return fmt.Errorf("public TestID = %q, want %q", result.TestID, wantID)
							}
							if row.enabled && (len(runner.requests) != 1 || runner.requests[0].LogUploadPrefix != "artifacts/runs/"+string(wantID)+"/enroot-recorded-upload-id") {
								return fmt.Errorf("public validation lost its log upload grouping")
							}
							return wantPublicOutput(leaf.publicOutput)(result)
						})
					} else {
						historytest.Replay(t, b.Build(), workflowName, func(ctx workflow.Context) error {
							result, err := leaf.run(ctx, m, c, leaf.legacyWorkload)
							if err == nil && (result == nil || result.Result != "PASS") {
								return fmt.Errorf("leaf report = %#v, want PASS", result)
							}
							return err
						})
					}
					if row.enabled {
						if len(runner.requests) != 1 || legacyCalls != 0 {
							t.Fatalf("Enroot/legacy calls = %d/%d", len(runner.requests), legacyCalls)
						}
						r := runner.requests[0]
						if !strings.HasPrefix(r.LogUploadPrefix, "artifacts/runs/") || !strings.HasSuffix(r.LogUploadPrefix, "/enroot-recorded-upload-id") {
							t.Errorf("lost recorded upload destination: %q", r.LogUploadPrefix)
						}
						if !reflect.DeepEqual(r.RetryPolicy, replayRecordedPolicy(leaf.timeout)) || !reflect.DeepEqual(r.RegistryCredentials, wantRegistryCredentials()) {
							t.Errorf("lost recorded retry/registry references: %#v", r)
						}
						wantSecrets := wantOverrideSecrets()
						if row.registryOnly {
							wantSecrets = nil
							if r.Environment["SCREEN_TEST_OVERRIDE_MODE"] != "disabled" {
								t.Error("registry-only replay lost disabled mode")
							}
						}
						if !reflect.DeepEqual(r.SecretEnvironment, wantSecrets) {
							t.Errorf("secret references = %#v, want %#v", r.SecretEnvironment, wantSecrets)
						}
						assertNoLegacyLeak(t, r)
					} else if legacyCalls != 1 || len(runner.requests) != 0 {
						t.Fatalf("legacy/Enroot calls = %d/%d", legacyCalls, len(runner.requests))
					}
				})
			}
		})
	}
}
