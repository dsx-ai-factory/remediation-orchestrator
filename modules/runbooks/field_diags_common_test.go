// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

const defaultDiagSrc = "diagnostics.example.invalid::bundle/synthetic"

// testEnv holds common test environment setup
type testEnv struct {
	env        *testsuite.TestWorkflowEnvironment
	nodeID     string
	logPath    string
	outputPath string
	module     *Module
	args       *fieldDiagsArgs
}

type fieldDiagnosticsOrderExecutor struct {
	events *[]string
	gpu    bool
}

func (e *fieldDiagnosticsOrderExecutor) ExecuteCommand(_ workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if args.Command == "grep" || strings.Contains(args.Command, "grep -qi") {
		*e.events = append(*e.events, "check")
		if e.gpu {
			return &command.ExecuteCommandResult{ExitCode: 0, Stdout: "0"}, nil
		}
	}
	return &command.ExecuteCommandResult{ExitCode: 0}, nil
}

func (e *fieldDiagnosticsOrderExecutor) WaitForResponse(_ workflow.Context, _ command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return nil, errors.New("unexpected WaitForResponse call")
}

// setupTestEnv creates a new test environment with common configuration
func setupTestEnv(t *testing.T) *testEnv {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	// Set fixed time for testing
	fixedTime := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	env.SetStartTime(fixedTime)

	nodeID := "test-node"
	logPath := "/tmp/logs/test-host-123456"
	outputPath := "/tmp/logs/test-host-123456-fieldiag.out"

	args := &fieldDiagsArgs{
		config: &ClusterConfig{},
		nodeID: NodeID(nodeID),
	}

	return &testEnv{
		env:        env,
		nodeID:     nodeID,
		logPath:    logPath,
		outputPath: outputPath,
		args:       args,
	}
}

// createMockCommand creates a mock command with the given parameters
func createMockCommand(nodeID, cmd string, args []string, exitCode int, err error) (commandtest.MockExecuteCommandArgs, *commandtest.MockCommandResponse) {
	cmdArgs := command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: cmd,
		Args:    args,
	}
	mockArgs := commandtest.NewMockExecuteCommandArgs(cmdArgs)

	return mockArgs, &commandtest.MockCommandResponse{
		Result: &command.ExecuteCommandResult{
			ExitCode: exitCode,
		},
		Error: err,
	}
}

// verifyWorkflowError is a helper function to verify workflow errors
func verifyWorkflowError(t *testing.T, err error, wantErr bool, errContains string) {
	if (err != nil) != wantErr {
		t.Errorf("error = %v, wantErr %v", err, wantErr)
		return
	}

	if wantErr && errContains != "" && (err == nil || !strings.Contains(err.Error(), errContains)) {
		t.Errorf("error = %v, should contain %v", err, errContains)
	}
}

// setupMockNodeRegistry creates a mock node registry based on whether we expect a hostname error
func setupMockNodeRegistry(nodeID string, expectHostnameError bool) *noderegistry.MockNodeRegistry {
	if expectHostnameError {
		return &noderegistry.MockNodeRegistry{
			GetNodeErr: fmt.Errorf("failed to get node: node not found"),
		}
	}
	return &noderegistry.MockNodeRegistry{
		Nodes: []*noderegistry.DatacenterNode{
			{
				DatacenterNodeID: nodeID,
				Hostname:         nodeID,
			},
		},
	}
}

func TestSetupPaths(t *testing.T) {
	tests := []struct {
		name          string
		mkdirExitCode int
		mkdirError    error
		wantErr       bool
		errContains   string
	}{
		{
			name:          "successful path setup",
			mkdirExitCode: 0,
			wantErr:       false,
		},
		{
			name:          "mkdir command fails",
			mkdirExitCode: 1,
			mkdirError:    fmt.Errorf("mkdir failed"),
			wantErr:       true,
			errContains:   "failed to create fieldiag directory",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			te := setupTestEnv(t)

			te.module = &Module{
				command:      commandtest.NewMockCommandExecutor(t, nil),
				nodeRegistry: setupMockNodeRegistry(te.nodeID, false),
				createDirectoryImpl: func(ctx workflow.Context, m *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
					if tt.mkdirError != nil || tt.mkdirExitCode != 0 {
						return nil, tt.mkdirError
					}
					return &CreateDirectoryResult{}, nil
				},
			}

			// Execute the workflow
			var logPath, outputPath string
			var err error
			te.env.ExecuteWorkflow(func(ctx workflow.Context) error {
				logPath, outputPath, err = setupPaths(ctx, te.module, te.args)
				return err
			})

			// Verify results
			verifyWorkflowError(t, err, tt.wantErr, tt.errContains)

			if !tt.wantErr {
				if logPath == "" {
					t.Error("setupPaths() logPath is empty")
				}
				if !strings.HasSuffix(outputPath, "-fieldiag.out") {
					t.Errorf("setupPaths() outputPath = %v, want suffix %v", outputPath, "-fieldiag.out")
				}
			}
		})
	}
}

func TestSetupDiagnosticEnv(t *testing.T) {
	type testCase struct {
		name           string
		rsyncExitCode  int
		rsyncError     error
		echoExitCode   int
		echoError      error
		lsExitCode     int
		lsError        error
		chmodExitCode  int
		chmodError     error
		lsmodExitCode  int
		lsmodError     error
		unloadExitCode int
		unloadError    error
		wantErr        bool
		errContains    string
	}

	tests := []testCase{
		{
			name:          "successful environment setup",
			rsyncExitCode: 0,
			echoExitCode:  0,
			lsExitCode:    0,
			chmodExitCode: 0,
			lsmodExitCode: 1,
			wantErr:       false,
		},
		{
			name:          "rsync fails",
			rsyncExitCode: 1,
			rsyncError:    fmt.Errorf("rsync failed"),
			wantErr:       true,
			errContains:   "failed to rsync diagnostic files",
		},
		{
			name:          "echo fails",
			rsyncExitCode: 0,
			echoExitCode:  1,
			echoError:     fmt.Errorf("echo failed"),
			wantErr:       true,
			errContains:   "failed to create nvidia-disable.conf",
		},
		{
			name:          "write exits non-zero",
			rsyncExitCode: 0,
			echoExitCode:  1,
			wantErr:       true,
			errContains:   "failed to create nvidia-disable.conf: exit code 1",
		},
		{
			name:          "chmod fails",
			rsyncExitCode: 0,
			echoExitCode:  0,
			lsExitCode:    0,
			chmodExitCode: 1,
			chmodError:    fmt.Errorf("chmod failed"),
			wantErr:       true,
			errContains:   "failed to make unloaddriver.sh executable",
		},
		{
			name:           "unload driver fails",
			rsyncExitCode:  0,
			echoExitCode:   0,
			lsExitCode:     0,
			chmodExitCode:  0,
			lsmodExitCode:  0,
			unloadExitCode: 1,
			unloadError:    fmt.Errorf("unload failed"),
			wantErr:        true,
			errContains:    "failed to unload driver after 5 attempts",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			te := setupTestEnv(t)

			// Set FieldiagSrc so the rsync mock matches
			te.args.config.FieldiagSrc = defaultDiagSrc

			// Create mock commands
			rsyncArgs, rsyncResp := createMockCommand(te.nodeID, "sudo", []string{"rsync", "-av", "--delete", "--exclude", "logs", defaultDiagSrc + "/", defaultFieldiagPath + "/"}, tt.rsyncExitCode, tt.rsyncError)
			echoArgs, echoResp := createMockCommand(te.nodeID, `printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`, nil, tt.echoExitCode, tt.echoError)
			lsArgs, lsResp := createMockCommand(te.nodeID, "ls", []string{"-l", defaultFieldiagPath + "/unloaddriver.sh"}, tt.lsExitCode, tt.lsError)
			chmodArgs, chmodResp := createMockCommand(te.nodeID, "sudo", []string{"chmod", "-R", "755", defaultFieldiagPath + "/unloaddriver.sh"}, tt.chmodExitCode, tt.chmodError)
			lsmodArgs, lsmodResp := createMockCommand(te.nodeID, "lsmod | grep nvidia", nil, tt.lsmodExitCode, tt.lsmodError)
			unloadArgs, unloadResp := createMockCommand(te.nodeID, "sudo", []string{defaultFieldiagPath + "/unloaddriver.sh"}, tt.unloadExitCode, tt.unloadError)

			// Set up mock responses
			mapping := map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				rsyncArgs:  rsyncResp,
				echoArgs:   echoResp,
				lsArgs:     lsResp,
				chmodArgs:  chmodResp,
				lsmodArgs:  lsmodResp,
				unloadArgs: unloadResp,
			}

			te.module = &Module{
				command: commandtest.NewMockCommandExecutor(t, mapping),
			}

			// Execute the workflow
			te.env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, err := setupDiagnosticEnv(ctx, te.module, te.args, true)
				return err
			})

			// Verify results
			verifyWorkflowError(t, te.env.GetWorkflowError(), tt.wantErr, tt.errContains)
		})
	}
}

func TestRunFieldDiagnostics(t *testing.T) {
	branches := []struct {
		name  string
		flags string
		want  func(te *testEnv) command.ExecuteCommandArgs
	}{
		{
			name:  "level1",
			flags: "--level1 --no_bmc",
			want: func(te *testEnv) command.ExecuteCommandArgs {
				return command.ExecuteCommandArgs{
					NodeID: te.nodeID,
					Command: fmt.Sprintf(`sudo bash -c '(cd %s && exec %s/fieldiag.sh --level1 --no_bmc --skip_os_check --fail_on_first_error --log "$1" | tee "$2")' bash`,
						defaultFieldiagPath, defaultFieldiagPath),
					Args:    []string{te.logPath, te.outputPath},
					Timeout: 3 * time.Hour,
				}
			},
		},
		{
			name:  "ist",
			flags: "--ist",
			want: func(te *testEnv) command.ExecuteCommandArgs {
				return command.ExecuteCommandArgs{
					NodeID: te.nodeID,
					Command: fmt.Sprintf(`sudo bash -c '(cd %s && tar -xzf "$1" && exec %s/fieldiag.sh --ist --skip_os_check --fail_on_first_error --log "$2" | tee "$3")' bash`,
						defaultFieldiagPath, defaultFieldiagPath),
					Args:    []string{te.args.config.IstTar, te.logPath, te.outputPath},
					Timeout: 3 * time.Hour,
				}
			},
		},
	}
	outcomes := []struct {
		name        string
		response    *commandtest.MockCommandResponse
		errContains string
	}{
		{name: "passes", response: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{}}},
		{name: "fails", response: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{ExitCode: 1, Stderr: "field diagnostics failed"}}},
		// only the mapped command times out, so these fail if the command differs
		{name: "times out", response: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{ExitCode: 124}}, errContains: "timed out"},
		{name: "errors", response: &commandtest.MockCommandResponse{Error: errors.New("ssh down")}, errContains: "ssh down"},
	}
	for _, branch := range branches {
		for _, outcome := range outcomes {
			t.Run(branch.name+" "+outcome.name, func(t *testing.T) {
				te := setupTestEnv(t)
				te.args.config.IstTar = "ist-1.2.tar.gz"
				want := branch.want(te)
				executor := commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
					commandtest.NewMockExecuteCommandArgs(want): outcome.response,
				})
				te.module = &Module{command: executor}

				var err error
				te.env.ExecuteWorkflow(func(ctx workflow.Context) error {
					err = runFieldDiagnostics(ctx, te.module, te.args, te.logPath, te.outputPath, branch.flags)
					return nil
				})

				verifyWorkflowError(t, err, outcome.errContains != "", outcome.errContains)
				executor.AssertExecuteCommandCalledWithArgs(t, want)
				if calls := executor.GetExecuteCommandCallCount(); calls != 1 {
					t.Errorf("ExecuteCommand calls = %d, want 1", calls)
				}
			})
		}
	}
}

func TestFieldDiagsCommonProdRunbook(t *testing.T) {
	for _, tc := range []struct {
		name        string
		grep        *commandtest.MockCommandResponse
		wantResult  string
		wantMessage string
	}{
		{name: "pass found", grep: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{}}, wantResult: "PASS", wantMessage: "COMMON field diagnostics pass"},
		{name: "pass missing", grep: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{ExitCode: 1}}, wantResult: "FAIL", wantMessage: "COMMON field diagnostics fail"},
		{name: "output unreadable", grep: &commandtest.MockCommandResponse{Error: errors.New("ssh down")}, wantResult: "FAIL", wantMessage: "Failed to read output file: ssh down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := setupTestEnv(t)
			te.args.config.FieldiagSrc = defaultDiagSrc
			const logPath = "/tmp/logs/240101-120000"
			const outputPath = "/tmp/logs/240101-120000-fieldiag.out"
			key := func(cmd string, cmdArgs ...string) commandtest.MockExecuteCommandArgs {
				return commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: te.nodeID, Command: cmd, Args: cmdArgs})
			}
			ok := &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{}}
			te.module = &Module{
				command: commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
					key("sudo", "rsync", "-av", "--delete", "--exclude", "logs", defaultDiagSrc+"/", defaultFieldiagPath+"/"):                ok,
					key(`printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`): ok,
					key("sudo", "chmod", "-R", "755", defaultFieldiagPath+"/unloaddriver.sh"):                                                ok,
					// lsmod exits 1 when no nvidia module is loaded, so setup skips the unload
					key("lsmod | grep nvidia"): {Result: &command.ExecuteCommandResult{ExitCode: 1}},
					key(`sudo bash -c '(cd /raid/scratch/FD && exec /raid/scratch/FD/fieldiag.sh --level1 --no_bmc --skip_os_check --fail_on_first_error --log "$1" | tee "$2")' bash`, logPath, outputPath): ok,
					key("grep", "-i", "Final Result: PASS", outputPath):   tc.grep,
					key("sudo rm -f /etc/modprobe.d/nvidia-disable.conf"): ok,
				}),
				filetransfer: &recordingFiletransfer{},
				createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
					return &CreateDirectoryResult{}, nil
				},
			}

			var result *report.Report
			te.env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, _ = withTestID(ctx, "field-diagnostics-test")
				var err error
				result, err = runCommonFieldDiagnostics(ctx, te.module, te.args, "--level1 --no_bmc", "COMMON")
				return err
			})

			if err := te.env.GetWorkflowError(); err != nil {
				t.Fatalf("runCommonFieldDiagnostics() error = %v", err)
			}
			if result == nil || result.Result != tc.wantResult || result.Message != tc.wantMessage || result.Category != "FIELD_DIAGS_COMMON" {
				t.Errorf("runCommonFieldDiagnostics() = %#v, want result %q, message %q, category FIELD_DIAGS_COMMON", result, tc.wantResult, tc.wantMessage)
			}
		})
	}
}

func TestRunCommonFieldDiagnosticsUploadOrdering(t *testing.T) {
	t.Parallel()

	events := []string{}
	uploader := &recordingFiletransfer{
		err: errors.New("upload rejected"),
		onUpload: func(filetransfer.UploadDirectoryArgs) {
			events = append(events, "upload")
		},
	}
	m := &Module{
		command:      &fieldDiagnosticsOrderExecutor{events: &events},
		filetransfer: uploader,
		createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			return &CreateDirectoryResult{}, nil
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.OnGetVersion(uploadDirectoryChangeID, workflow.Version(1), workflow.Version(1)).Return(workflow.Version(1)).Once()
	defer env.AssertExpectations(t)
	var result *report.Report
	var testID TestID
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, testID = withTestID(ctx, "field-diagnostics-test")
		var err error
		result, err = runCommonFieldDiagnostics(ctx, m, &fieldDiagsArgs{
			config: &ClusterConfig{},
			nodeID: NodeID("node-1"),
		}, "--level1 --no_bmc", "COMMON")
		return err
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("runCommonFieldDiagnostics() error = %v", err)
	}
	if result == nil || result.Result != "PASS" {
		t.Fatalf("runCommonFieldDiagnostics() result = %#v, want PASS", result)
	}
	if got := strings.Join(events, ","); got != "check,upload" {
		t.Errorf("event order = %q, want %q", got, "check,upload")
	}
	wantArgs := filetransfer.UploadDirectoryArgs{
		NodeID:            "node-1",
		Directory:         defaultLogPath,
		Prefix:            fmt.Sprintf("artifacts/runs/%s/diags", testID),
		ClearAfterSuccess: true,
	}
	if len(uploader.args) != 1 || uploader.args[0] != wantArgs {
		t.Errorf("UploadDirectory() calls = %#v, want [%#v]", uploader.args, wantArgs)
	}
}

func TestRunCommonFieldDiagnosticsRemovesNvidiaDisableConf(t *testing.T) {
	t.Parallel()

	const write = `printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`
	const legacyWrite = "echo -e blacklist nvidia\ninstall nvidia /bin/false | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null"
	const removal = "sudo rm -f /etc/modprobe.d/nvidia-disable.conf"
	for _, tc := range []struct {
		name        string
		version     workflow.Version
		results     map[string]*command.ExecuteCommandResult
		errs        map[string]error
		cancel      bool
		wantWrite   string
		wantRemoved bool
		wantErr     string
	}{
		{name: "diagnostics pass", version: 1, wantWrite: write, wantRemoved: true},
		{name: "diagnostics fail", version: 1, errs: map[string]error{"fieldiag.sh": errors.New("ssh down")}, wantWrite: write, wantRemoved: true, wantErr: "ssh down"},
		{name: "rsync fails before the write", version: 1, errs: map[string]error{"rsync": errors.New("rsync failed")}, wantErr: "rsync failed"},
		{name: "write exits non-zero", version: 1, results: map[string]*command.ExecuteCommandResult{write: {ExitCode: 1, Stderr: "read-only file system"}}, wantWrite: write, wantRemoved: true, wantErr: "exit code 1"},
		{name: "removal exits non-zero", version: 1, results: map[string]*command.ExecuteCommandResult{removal: {ExitCode: 1, Stderr: "permission denied"}}, wantWrite: write, wantRemoved: true, wantErr: "exit code 1"},
		{name: "workflow cancelled during diagnostics", version: 1, cancel: true, wantWrite: write, wantRemoved: true, wantErr: "canceled"},
		{name: "history before the cleanup keeps the old write", version: workflow.DefaultVersion, results: map[string]*command.ExecuteCommandResult{legacyWrite: {ExitCode: 1}}, wantWrite: legacyWrite},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			executor := &mockCommandModule{executeCommandFunc: func(ctx workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				// a cancelled context never reaches the node, as with the real module
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				calls = append(calls, strings.Join(append([]string{a.Command}, a.Args...), " "))
				if strings.Contains(a.Command, "fieldiag.sh") && tc.cancel {
					return nil, workflow.Sleep(ctx, time.Hour)
				}
				for match, err := range tc.errs {
					if strings.Contains(calls[len(calls)-1], match) {
						return nil, err
					}
				}
				if result, ok := tc.results[a.Command]; ok {
					return result, nil
				}
				if a.Command == "lsmod | grep nvidia" {
					// lsmod exits 1 when no nvidia module is loaded, so setup skips the unload
					return &command.ExecuteCommandResult{ExitCode: 1}, nil
				}
				return &command.ExecuteCommandResult{}, nil
			}}
			m := &Module{
				command:      executor,
				filetransfer: &recordingFiletransfer{},
				createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
					return &CreateDirectoryResult{}, nil
				},
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion(fieldDiagsNvidiaDisableCleanupChangeID, workflow.DefaultVersion, workflow.Version(1)).Return(tc.version).Once()
			if tc.cancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Minute)
			}
			var err error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, _ = withTestID(ctx, "field-diagnostics-test")
				_, err = runCommonFieldDiagnostics(ctx, m, &fieldDiagsArgs{config: &ClusterConfig{}, nodeID: "node-1"}, "--level1 --no_bmc", "COMMON")
				return nil
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("runCommonFieldDiagnostics() error = %v, want %q", err, tc.wantErr)
			}
			wrote := slices.Contains(calls, tc.wantWrite)
			if tc.wantWrite == "" {
				wrote = slices.Contains(calls, write) || slices.Contains(calls, legacyWrite)
			}
			if wrote != (tc.wantWrite != "") {
				t.Errorf("ExecuteCommand calls %q, want write %q", calls, tc.wantWrite)
			}
			removed := slices.Index(calls, removal)
			switch {
			case !tc.wantRemoved && removed >= 0:
				t.Errorf("ExecuteCommand calls %q remove the config, want no removal", calls)
			case tc.wantRemoved && removed != len(calls)-1:
				t.Errorf("ExecuteCommand calls %q, want %q last", calls, removal)
			}
		})
	}
}

func TestUploadLogsRequiresFiletransfer(t *testing.T) {
	t.Parallel()

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, _ = withTestID(ctx, "field-diagnostics-test")
		return (&Module{}).uploadLogs(ctx, "node-1", defaultLogPath)
	})

	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "filetransfer module is required") {
		t.Fatalf("uploadLogs() error = %v, want missing filetransfer error", err)
	}
}

func TestUploadLogsUsesInvocationPrefix(t *testing.T) {
	for _, id := range []string{"test_suite_field_diags", "field_diagnostics", "ist_diagnostics", "hgx_diagnostics", "gpu_diagnostics", "custom_test_123"} {
		t.Run(id, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			uploader := &recordingFiletransfer{}
			m := &Module{filetransfer: uploader}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return m.uploadLogs(workflow.WithValue(ctx, testIDContextKey{}, TestID(id)), "node", "/operator/logs")
			})
			want := filetransfer.UploadDirectoryArgs{NodeID: "node", Directory: "/operator/logs", Prefix: "artifacts/runs/" + id + "/diags", ClearAfterSuccess: true}
			if env.GetWorkflowError() != nil || len(uploader.args) != 1 || uploader.args[0] != want {
				t.Fatalf("uploads=%+v error=%v", uploader.args, env.GetWorkflowError())
			}
		})
	}
}

func TestUploadLogsFailureBoundary(t *testing.T) {
	for _, stage := range []string{"missing uploader", "missing identity", "upload"} {
		t.Run(stage, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			cause := errors.New("injected upload failure")
			uploader := &recordingFiletransfer{err: cause}
			m := &Module{filetransfer: uploader}
			if stage == "missing uploader" {
				m.filetransfer = nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				if stage == "upload" {
					ctx = workflow.WithValue(ctx, testIDContextKey{}, TestID("test"))
				}
				err := m.uploadLogs(ctx, "node", "/operator/logs")
				if stage == "upload" {
					if !errors.Is(err, cause) {
						t.Errorf("error=%v", err)
					}
				} else {
					want := "filetransfer module is required"
					if stage == "missing identity" {
						want = "test ID required for upload"
					}
					if err == nil || !strings.Contains(err.Error(), want) {
						t.Errorf("error=%v want=%s", err, want)
					}
				}
				return nil
			})
			wantUploads := 0
			if stage == "upload" {
				wantUploads = 1
			}
			if env.GetWorkflowError() != nil || len(uploader.args) != wantUploads {
				t.Fatalf("uploads=%d error=%v", len(uploader.args), env.GetWorkflowError())
			}
		})
	}
}

// Preserve configuration reads across asynchronous setup and execution.
func TestExtractionFieldReadsAcrossSetupAndUnload(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	args := &fieldDiagsArgs{config: &ClusterConfig{FieldiagSrc: "before", IstTar: "before.tar.gz", GpuDriverUnloadWait: "1h"}, nodeID: "before"}
	creates, unloads, pipelines := 0, 0, 0
	exec := &mockCommandModule{waitForResponseFunc: func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
		return nil, errors.New("unexpected wait")
	}, executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		if len(a.Args) > 0 && a.Args[0] == "rsync" {
			if a.NodeID != "after-create" || !strings.Contains(strings.Join(a.Args, " "), "after-source/") {
				t.Fatalf("rsync=%+v", a)
			}
			args.nodeID = "after-rsync"
		}
		if len(a.Args) == 1 && strings.HasSuffix(a.Args[0], "/unloaddriver.sh") {
			unloads++
			if a.NodeID != "after-rsync" {
				t.Fatalf("unload=%+v", a)
			}
			if unloads < 3 {
				args.config.GpuDriverUnloadWait = map[int]string{1: "1s", 2: "2s"}[unloads]
				return nil, errors.New("busy")
			}
			args.config.IstTar = "after-unload.tar.gz"
		}
		if strings.Contains(a.Command, "/fieldiag.sh ") {
			pipelines++
			if len(a.Args) == 0 || a.Args[0] != "after-unload.tar.gz" {
				t.Fatalf("pipeline=%+v", a)
			}
		}
		return &command.ExecuteCommandResult{}, nil
	}}
	m := &Module{command: exec, createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
		creates++
		args.config.FieldiagSrc = "after-source"
		args.nodeID = "after-create"
		return &CreateDirectoryResult{}, nil
	}}
	var elapsed time.Duration
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		start := workflow.Now(ctx)
		_, err := runCommonFieldDiagnostics(ctx, m, args, "--ist", "IST")
		elapsed = workflow.Now(ctx).Sub(start)
		return err
	})
	if env.GetWorkflowError() != nil {
		t.Fatal(env.GetWorkflowError())
	}
	if creates != 2 || unloads != 3 || pipelines != 1 || elapsed != 3*time.Second {
		t.Fatalf("creates=%d unloads=%d pipelines=%d elapsed=%v", creates, unloads, pipelines, elapsed)
	}
}
