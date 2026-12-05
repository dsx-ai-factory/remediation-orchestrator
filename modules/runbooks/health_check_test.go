// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type healthCheckFeatureFlags struct {
	*featureflags.MockFeatureFlags
	enabled   bool
	err       error
	callCount int
	names     []string
}

func (m *healthCheckFeatureFlags) IsEnabled(_ workflow.Context, name string) (bool, error) {
	m.callCount++
	m.names = append(m.names, name)
	return m.enabled, m.err
}

func TestHealthCheckProdRunbook(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	tests := []struct {
		name               string
		directSSH          bool
		featureFlagEnabled bool
		featureFlagError   error
		wantError          string
	}{
		{
			name:             "direct SSH argument bypasses feature flag",
			directSSH:        true,
			featureFlagError: fmt.Errorf("feature flag must not be consulted"),
		},
		{
			name:               "enabled feature flag selects SSH",
			featureFlagEnabled: true,
		},
		{
			name:      "disabled feature flag rejects removed Wfrun path",
			wantError: "wfrun-based health check is no longer supported",
		},
		{
			name:             "feature flag lookup failure rejects removed Wfrun path",
			featureFlagError: fmt.Errorf("feature flag unavailable"),
			wantError:        "wfrun-based health check is no longer supported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()
			env.OnGetVersion(
				"healthcheck-via-ssh",
				workflow.DefaultVersion,
				workflow.Version(2),
			).Return(workflow.Version(1))

			featureFlags := &healthCheckFeatureFlags{
				MockFeatureFlags: featureflags.NewMockFeatureFlags(nil),
				enabled:          tt.featureFlagEnabled,
				err:              tt.featureFlagError,
			}
			runbookModule := &Module{
				healthCheckScriptPath: "/opt/operator/health.py",
				featureFlags:          featureFlags,
				command: commandtest.NewMockCommandExecutor(t, commandtest.CreateMockMapping(
					command.ExecuteCommandArgs{
						Command: "sudo",
						Args: []string{
							"/opt/operator/health.py",
							"-v",
							"--no-slurm",
						},
					},
					map[string]commandtest.MockResponse{
						"test-node": {
							ExitCode: 0,
							Stdout:   `{"checks_count": 1, "fail_count": 0, "summary": "All checks passed"}`,
						},
					},
				)),
			}
			args := &HealthCheckArgs{
				config:    &ClusterConfig{},
				nodeID:    "test-node",
				directSSH: tt.directSSH,
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) (*HealthCheckResult, error) {
				return healthCheckProdRunbook(ctx, runbookModule, args)
			})

			var result *HealthCheckResult
			err := env.GetWorkflowResult(&result)
			wantFeatureFlagCalls := 1
			if tt.directSSH {
				wantFeatureFlagCalls = 0
			}
			if got := featureFlags.callCount; got != wantFeatureFlagCalls {
				t.Fatalf("feature flag call count = %d, want %d", got, wantFeatureFlagCalls)
			}
			if wantFeatureFlagCalls == 1 {
				if got, want := featureFlags.names[0], "healthcheck_via_ssh"; got != want {
					t.Fatalf("feature flag name = %q, want %q", got, want)
				}
			}
			if tt.wantError != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantError)
				}
				if !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("expected error containing %q, got %q", tt.wantError, err)
				}
				return
			}

			if err != nil {
				t.Fatalf("healthCheckProdRunbook() error = %v", err)
			}
			if result == nil || result.Results == nil {
				t.Fatalf("healthCheckProdRunbook() result = %#v, want populated results", result)
			}
			if got, want := result.Results.Result, "PASS"; got != want {
				t.Errorf("healthCheckProdRunbook() result = %q, want %q", got, want)
			}
		})
	}
}

func TestHealthCheckDirectSSHRunbook(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	tests := []struct {
		name                  string
		healthCheckScriptPath string
		mockResponse          commandtest.MockResponse
		expectedResult        *ResultsReport
	}{
		{
			name: "successful health check",
			mockResponse: commandtest.MockResponse{
				ExitCode: 0,
				Stdout:   "{\"checks_count\": 2, \"fail_count\": 0, \"summary\": \"All checks passed\"}",
				Stderr:   "",
			},
			expectedResult: &ResultsReport{
				Result:   "PASS",
				ExitCode: 0,
				Category: "HEALTH",
				Message:  "Healthcheck Passed",
				TestOutput: &TestOutput{
					ResultType: HealthCheck,
					Result:     json.RawMessage("{\"checks_count\": 2, \"fail_count\": 0, \"summary\": \"All checks passed\"}"),
				},
			},
		},
		{
			name: "failed running healthcheck.py",
			mockResponse: commandtest.MockResponse{
				ExitCode: 1,
				Stdout:   "",
				Stderr:   "ModuleNotFoundError",
			},
			expectedResult: &ResultsReport{
				Result:   "FAIL",
				ExitCode: 1,
				Category: "HEALTH",
				Message:  "ModuleNotFoundError",
			},
		},
		{
			name: "error executing command",
			mockResponse: commandtest.MockResponse{
				ExitCode: 127,
				Stdout:   "",
				Stderr:   "/opt/operator/health.py: No such file or directory",
			},
			expectedResult: &ResultsReport{
				Result:   "FAIL",
				ExitCode: 127,
				Category: "HEALTH",
				Message:  "/opt/operator/health.py: No such file or directory",
			},
		},
		{
			name: "incomplete healthcheck output",
			mockResponse: commandtest.MockResponse{
				ExitCode: 0,
				Stdout:   "not a valid json output",
				Stderr:   "",
			},
			expectedResult: &ResultsReport{
				Result:   "FAIL",
				ExitCode: 0,
				Category: "HEALTH",
				Message:  "Decoding healthcheck output json: ",
			},
		},
		{
			name: "empty healthcheck output",
			mockResponse: commandtest.MockResponse{
				ExitCode: 0,
				Stdout:   "",
				Stderr:   "",
			},
			expectedResult: &ResultsReport{
				Result:   "FAIL",
				ExitCode: 0,
				Category: "HEALTH",
				Message:  "Decoding healthcheck output json: Healthcheck output is incomplete or empty",
			},
		},
		{
			name: "healthcheck failed with failed details",
			mockResponse: commandtest.MockResponse{
				ExitCode: 0,
				Stdout:   "{\"checks_count\": 2, \"fail_count\": 1, \"summary\": \"1/2 checks failed\", \"passed_checks\": [\"check1\"], \"failed_detail\": [{\"name\": \"hw_drv_net_ib_devinfo_cx7\", \"error\": [\"No IB devices found\"]}]}",
			},
			expectedResult: &ResultsReport{
				Result:   "FAIL",
				ExitCode: 0,
				Category: "HEALTH",
				Message:  "1/2 checks failed",
				TestOutput: &TestOutput{
					ResultType: HealthCheck,
					Result:     json.RawMessage("{\"checks_count\": 2, \"fail_count\": 1, \"summary\": \"1/2 checks failed\", \"passed_checks\": [\"check1\"], \"failed_detail\": [{\"name\": \"hw_drv_net_ib_devinfo_cx7\", \"error\": [\"No IB devices found\"]}]}"),
				},
			},
		},
		{
			name:                  "custom healthcheck script path",
			healthCheckScriptPath: "/opt/custom/health.py",
			mockResponse: commandtest.MockResponse{
				ExitCode: 0,
				Stdout:   "{\"checks_count\": 1, \"fail_count\": 0, \"summary\": \"All checks passed\"}",
				Stderr:   "",
			},
			expectedResult: &ResultsReport{
				Result:   "PASS",
				ExitCode: 0,
				Category: "HEALTH",
				Message:  "Healthcheck Passed",
				TestOutput: &TestOutput{
					ResultType: HealthCheck,
					Result:     json.RawMessage("{\"checks_count\": 1, \"fail_count\": 0, \"summary\": \"All checks passed\"}"),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := testSuite.NewTestWorkflowEnvironment()

			// Mock the function
			mockModule := &Module{healthCheckScriptPath: "/opt/operator/health.py"}
			scriptPath := tt.healthCheckScriptPath
			if scriptPath == "" {
				scriptPath = "/opt/operator/health.py"
			}
			baseCmd := command.ExecuteCommandArgs{
				Command: "sudo",
				Args:    []string{scriptPath, "-v", "--no-slurm"},
			}
			mockModule.command = commandtest.NewMockCommandExecutor(t, commandtest.CreateMockMapping(
				baseCmd,
				map[string]commandtest.MockResponse{
					"test-node": tt.mockResponse,
				},
			))

			// Create test arguments
			args := &HealthCheckArgs{
				config: &ClusterConfig{
					HealthCheckScriptPath: tt.healthCheckScriptPath,
				},
				nodeID: "test-node",
			}

			// Execute the workflow
			env.ExecuteWorkflow(func(ctx workflow.Context) (*HealthCheckResult, error) {
				return healthCheckProdRunbook(ctx, mockModule, args)
			})

			// Get the result
			var result *HealthCheckResult
			err := env.GetWorkflowResult(&result)
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			// Validate results
			if result == nil {
				t.Errorf("expected non-nil result, got nil")
				return
			}

			if result.Results == nil {
				t.Errorf("expected non-nil result.Results, got nil")
				return
			}

			if result.Results.Result != tt.expectedResult.Result {
				t.Errorf("Result mismatch: expected %s, got %s",
					tt.expectedResult.Result, result.Results.Result)
			}

			if result.Results.ExitCode != tt.expectedResult.ExitCode {
				t.Errorf("ExitCode mismatch: expected %d, got %d",
					tt.expectedResult.ExitCode, result.Results.ExitCode)
			}

			if result.Results.Category != tt.expectedResult.Category {
				t.Errorf("Category mismatch: expected %s, got %s",
					tt.expectedResult.Category, result.Results.Category)
			}

			if tt.expectedResult.Message != "" && !strings.Contains(result.Results.Message, tt.expectedResult.Message) {
				t.Errorf("Message mismatch: expected %s, got %s",
					tt.expectedResult.Message, result.Results.Message)
			}

			// Validate test output
			if tt.expectedResult.TestOutput == nil {
				if result.Results.TestOutput != nil {
					t.Errorf("expected nil result.TestOutput, got non-nil")
				}
				return
			}

			if result.Results.TestOutput == nil {
				t.Errorf("expected non-nil result.TestOutput, got nil")
				return
			}

			if result.Results.TestOutput.ResultType != tt.expectedResult.TestOutput.ResultType {
				t.Errorf("ResultType mismatch: expected %s, got %s",
					tt.expectedResult.TestOutput.ResultType, result.Results.TestOutput.ResultType)
			}

			compactJSON := func(raw json.RawMessage) string {
				if len(raw) == 0 {
					return ""
				}
				var buf bytes.Buffer
				if err := json.Compact(&buf, raw); err != nil {
					return string(raw)
				}
				return buf.String()
			}

			if compactJSON(result.Results.TestOutput.Result) != compactJSON(tt.expectedResult.TestOutput.Result) {
				t.Errorf("Result mismatch: expected %s, got %s",
					tt.expectedResult.TestOutput.Result, result.Results.TestOutput.Result)
			}
		})
	}
}

func TestHealthCheckConfiguredPath(t *testing.T) {
	for _, tc := range []struct {
		name, environment, module, caller, want string
	}{
		{"historical omitted module config", "/opt/operator/health.py", "", "", "/opt/operator/health.py"},
		{"module overrides process", "/opt/operator/health.py", "/opt/module/health.py", "", "/opt/module/health.py"},
		{"caller overrides module", "/opt/operator/health.py", "/opt/module/health.py", "/opt/caller/health.py", "/opt/caller/health.py"},
		{"caller without default", "", "", "/opt/caller/health.py", "/opt/caller/health.py"},
		{"whitespace is explicit", "/opt/operator/health.py", "/opt/module/health.py", " ", " "},
		{"missing configuration", "", "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RUNBOOKS_HEALTH_CHECK_SCRIPT_PATH", tc.environment)
			calls := 0
			executor := &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				calls++
				if len(a.Args) != 3 || a.Args[0] != tc.want || a.Args[1] != "-v" || a.Args[2] != "--no-slurm" {
					t.Errorf("unexpected command: %+v", a)
				}
				return &command.ExecuteCommandResult{Stdout: `{"checks_count":1}`}, nil
			}}
			var cfg ModuleConfig
			if _, err := toml.Decode(fmt.Sprintf("healthcheck_script_path = %q", tc.module), &cfg); err != nil {
				t.Fatal(err)
			}
			m, err := NewModule(&cfg, executor, &mockRegistry{}, featureflags.NewMockFeatureFlags(nil), nil, nil, nil, "synthetic", worker.NewMockWorker())
			if err != nil {
				t.Fatal(err)
			}
			// A module keeps its constructor input even if the process environment changes.
			t.Setenv("RUNBOOKS_HEALTH_CHECK_SCRIPT_PATH", "/changed-after-construction")
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			result, err := executeHealthBoundary(t, env, func(ctx workflow.Context) (*HealthCheckResult, error) {
				return healthCheckProdRunbook(ctx, m, &HealthCheckArgs{config: &ClusterConfig{HealthCheckScriptPath: tc.caller}, nodeID: "node-1"})
			})
			if tc.want == "" {
				if result != nil || calls != 0 || err == nil || err.Error() != "failed to execute healthcheck via ssh: health check script path is not configured" {
					t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
				}
			} else if err != nil || result == nil || result.Results.Result != "PASS" || calls != 1 {
				t.Fatalf("result=%+v calls=%d err=%v", result, calls, err)
			}
		})
	}
}
