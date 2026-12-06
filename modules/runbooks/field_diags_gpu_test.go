// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"fmt"
	"reflect"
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
)

// mockRegistry implements noderegistry.NodeRegistry
type mockRegistry struct {
	node *noderegistry.DatacenterNode
	err  error
}

func (f *mockRegistry) GetNode(ctx workflow.Context, id string) (*noderegistry.DatacenterNode, error) {
	return f.node, f.err
}

func (f *mockRegistry) ListNodes(ctx workflow.Context, page, pageSize int) ([]*noderegistry.DatacenterNode, error) {
	return nil, nil
}

func (f *mockRegistry) GetNodeBySystemNodeID(ctx workflow.Context, clusterID, systemName, systemNodeID string) (*noderegistry.DatacenterNode, error) {
	return nil, nil
}

func (f *mockRegistry) GetNodeByHostname(ctx workflow.Context, clusterID, hostname string) (*noderegistry.DatacenterNode, error) {
	return f.node, f.err
}

func (f *mockRegistry) ListNodesWithFilters(ctx workflow.Context, args noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	return &noderegistry.ListNodesWithFiltersResult{Nodes: []*noderegistry.DatacenterNode{}, Total: 0}, nil
}

// mockCreateDirectorySuccess always succeeds
func mockCreateDirectorySuccess(ctx workflow.Context, m *Module, args *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
	return &CreateDirectoryResult{}, nil
}

// timeoutExecutor wraps a MockCommandExecutor to return ExitCode=124 when "/fieldiag.sh" appears.
type timeoutExecutor struct {
	base *commandtest.MockCommandExecutor
}

func (t *timeoutExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if strings.Contains(args.Command, "/fieldiag.sh") {
		return &command.ExecuteCommandResult{ExitCode: 124, Stderr: "timeout"}, nil
	}
	return t.base.ExecuteCommand(ctx, args)
}

func (t *timeoutExecutor) WaitForResponse(ctx workflow.Context, args command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return t.base.WaitForResponse(ctx, args)
}

// grepSuccessExecutor wraps a MockCommandExecutor to return Stdout="0" when "grep -qi" appears.
type grepSuccessExecutor struct {
	base *commandtest.MockCommandExecutor
}

type recordingFieldDiagsLogger struct {
	warnings []recordedFieldDiagsWarning
}

type recordedFieldDiagsWarning struct {
	message string
	fields  []interface{}
}

func (*recordingFieldDiagsLogger) Debug(string, ...interface{}) {}
func (*recordingFieldDiagsLogger) Info(string, ...interface{})  {}
func (l *recordingFieldDiagsLogger) Warn(message string, fields ...interface{}) {
	l.warnings = append(l.warnings, recordedFieldDiagsWarning{message: message, fields: fields})
}
func (*recordingFieldDiagsLogger) Error(string, ...interface{}) {}

func (g *grepSuccessExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if strings.Contains(args.Command, "grep -qi") {
		return &command.ExecuteCommandResult{ExitCode: 0, Stdout: "0"}, nil
	}
	return g.base.ExecuteCommand(ctx, args)
}

func (g *grepSuccessExecutor) WaitForResponse(ctx workflow.Context, args command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return g.base.WaitForResponse(ctx, args)
}

var (
	_ command.CommandExecutor = (*timeoutExecutor)(nil)
	_ command.CommandExecutor = (*grepSuccessExecutor)(nil)
)

func TestFieldDiagsGpuProdRunbook(t *testing.T) {
	var suite testsuite.WorkflowTestSuite

	args := &fieldDiagsGpuArgs{
		config: &ClusterConfig{},
		nodeID: NodeID("test-node-id"),
	}

	nodeCommand := func(cmd string, cmdArgs ...string) commandtest.MockExecuteCommandArgs {
		return commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: string(args.nodeID), Command: cmd, Args: cmdArgs})
	}
	rsyncCmd := nodeCommand("sudo rsync -av --delete --exclude 'logs'", "diagnostics.example.invalid::bundle/synthetic/", "/raid/scratch/FD/")
	writeCmd := nodeCommand(`printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`)
	unloadCmd := nodeCommand("sudo /raid/scratch/FD/unloaddriver.sh")
	removeCmd := nodeCommand("sudo rm -f /etc/modprobe.d/nvidia-disable.conf")
	ok := &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{}}
	// run executes the runbook in a closure: a workflow argument goes through the
	// data converter, which drops the Module's unexported fields.
	run := func(mod *Module) *testsuite.TestWorkflowEnvironment {
		env := suite.NewTestWorkflowEnvironment()
		env.SetStartTime(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
		env.ExecuteWorkflow(func(ctx workflow.Context) (*fieldDiagsGpuResult, error) {
			ctx, _ = withTestID(ctx, "test_suite_field_diags")
			return fieldDiagsGpuProdRunbook(ctx, mod, args)
		})
		return env
	}
	requireWorkflowError := func(t *testing.T, env *testsuite.TestWorkflowEnvironment, want string) {
		t.Helper()
		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("workflow error = %v, want %q", err, want)
		}
	}

	t.Run("GetNodeError", func(t *testing.T) {
		mod := &Module{
			gpuFieldDiagSource:  "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:        &mockRegistry{node: nil, err: errors.New("no node")},
			command:             commandtest.NewMockCommandExecutor(t, nil),
			filetransfer:        &recordingFiletransfer{},
			createDirectoryImpl: mockCreateDirectorySuccess,
		}

		requireWorkflowError(t, run(mod), "failed to get node info: no node")
	})

	t.Run("MkdirFieldiagError", func(t *testing.T) {
		mod := &Module{
			gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host1"}, err: nil},
			command:            commandtest.NewMockCommandExecutor(t, nil),
			filetransfer:       &recordingFiletransfer{},
			createDirectoryImpl: func(_ workflow.Context, _ *Module, dir *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
				if dir.dirPath == "/raid/scratch/FD" {
					return nil, fmt.Errorf("mkdir fail")
				}
				return &CreateDirectoryResult{}, nil
			},
		}

		requireWorkflowError(t, run(mod), `failed to create "/raid/scratch/FD": mkdir fail`)
	})

	t.Run("RsyncError", func(t *testing.T) {
		mod := &Module{
			gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host2"}, err: nil},
			command: commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				rsyncCmd: {Error: fmt.Errorf("rsync error")},
			}),
			filetransfer:        &recordingFiletransfer{},
			createDirectoryImpl: mockCreateDirectorySuccess,
		}

		requireWorkflowError(t, run(mod), "failed to execute rsync command: rsync error")
	})

	t.Run("ShellConfigWriteError", func(t *testing.T) {
		mod := &Module{
			gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host3"}, err: nil},
			command: commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				rsyncCmd:  ok,
				writeCmd:  {Error: fmt.Errorf("tee fail")},
				removeCmd: ok,
			}),
			filetransfer:        &recordingFiletransfer{},
			createDirectoryImpl: mockCreateDirectorySuccess,
		}

		requireWorkflowError(t, run(mod), "failed to execute command: tee fail")
	})

	t.Run("FieldiagScriptTimeout", func(t *testing.T) {
		baseMock := commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
			rsyncCmd:  ok,
			writeCmd:  ok,
			unloadCmd: ok,
			removeCmd: ok,
		})
		mod := &Module{
			gpuFieldDiagSource:  "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:        &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host4"}, err: nil},
			command:             &timeoutExecutor{base: baseMock},
			filetransfer:        &recordingFiletransfer{},
			createDirectoryImpl: mockCreateDirectorySuccess,
		}
		requireWorkflowError(t, run(mod), "fieldiag script timed out: timeout")
	})

	t.Run("HappyPath", func(t *testing.T) {
		baseMock := commandtest.NewMockCommandExecutor(t, map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
			rsyncCmd:  ok,
			writeCmd:  ok,
			unloadCmd: ok,
			nodeCommand(`sudo bash -c '(cd /raid/scratch/FD && exec /raid/scratch/FD/fieldiag.sh --gpufielddiag --skip_os_check --fail_on_first_error --log "$1" | tee "$2")' bash`,
				"/tmp/logs/host5-240102-030405", "/tmp/logs/host5-240102-030405-fieldiag.out"): ok,
			removeCmd: ok,
		})
		mod := &Module{
			gpuFieldDiagSource:  "diagnostics.example.invalid::bundle/synthetic",
			nodeRegistry:        &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host5"}, err: nil},
			command:             &grepSuccessExecutor{base: baseMock},
			filetransfer:        &recordingFiletransfer{},
			createDirectoryImpl: mockCreateDirectorySuccess,
		}

		env := run(mod)
		if !env.IsWorkflowCompleted() {
			t.Fatal("workflow did not complete")
		}
		var res fieldDiagsGpuResult
		if err := env.GetWorkflowResult(&res); err != nil {
			t.Fatalf("expected no error in success path, got: %v", err)
		}
		if res.Results.Result != "PASS" {
			t.Errorf("expected PASS, got: %s", res.Results.Result)
		}
		if res.Results.Message != "GPU Field diagnostics passed" {
			t.Errorf("unexpected message: %s", res.Results.Message)
		}
	})
}

func TestFieldDiagsGpuUploadOrdering(t *testing.T) {
	t.Parallel()

	events := []string{}
	uploader := &recordingFiletransfer{
		err: errors.New("upload rejected"),
		onUpload: func(filetransfer.UploadDirectoryArgs) {
			events = append(events, "upload")
		},
	}
	m := &Module{
		gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
		nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host1"}},
		command:            &fieldDiagnosticsOrderExecutor{events: &events, gpu: true},
		filetransfer:       uploader,
		createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			return &CreateDirectoryResult{}, nil
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	logger := &recordingFieldDiagsLogger{}
	testSuite.SetLogger(logger)
	env := testSuite.NewTestWorkflowEnvironment()
	env.OnGetVersion(uploadDirectoryChangeID, workflow.Version(1), workflow.Version(1)).Return(workflow.Version(1)).Once()
	defer env.AssertExpectations(t)
	var result *fieldDiagsGpuResult
	var testID TestID
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, testID = withTestID(ctx, "field-diagnostics-test")
		var err error
		result, err = fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{
			config: &ClusterConfig{},
			nodeID: NodeID("node-1"),
		})
		return err
	})

	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("fieldDiagsGpuProdRunbook() error = %v", err)
	}
	if result == nil || result.Results == nil || result.Results.Result != "PASS" {
		t.Fatalf("fieldDiagsGpuProdRunbook() result = %#v, want PASS", result)
	}
	if got := strings.Join(events, ","); got != "check,upload" {
		t.Errorf("event order = %q, want %q", got, "check,upload")
	}
	wantArgs := filetransfer.UploadDirectoryArgs{
		NodeID:            "node-1",
		Directory:         "/tmp/logs",
		Prefix:            fmt.Sprintf("artifacts/runs/%s/diags", testID),
		ClearAfterSuccess: true,
	}
	if len(uploader.args) != 1 || uploader.args[0] != wantArgs {
		t.Errorf("UploadDirectory() calls = %#v, want [%#v]", uploader.args, wantArgs)
	}
	if len(logger.warnings) != 1 {
		t.Fatalf("workflow warnings = %#v, want one upload failure warning", logger.warnings)
	}
	warning := logger.warnings[0]
	if warning.message != "Failed to upload logs, but continuing to complete runbook" {
		t.Errorf("warning message = %q", warning.message)
	}
	if len(warning.fields) != 2 || warning.fields[0] != "error" {
		t.Fatalf("warning fields = %#v, want error field", warning.fields)
	}
	loggedErr, ok := warning.fields[1].(error)
	if !ok || !errors.Is(loggedErr, uploader.err) {
		t.Errorf("logged error = %#v, want wrapping %v", warning.fields[1], uploader.err)
	}
}

func TestFieldDiagsGpuHostnameCheck(t *testing.T) {
	t.Parallel()

	stop := errors.New("synthetic stop")
	for hostname, wantErr := range map[string]string{
		"host1'$(id)'": "node node-1 has invalid hostname",
		"":             stop.Error(),
	} {
		t.Run("hostname="+hostname, func(t *testing.T) {
			directories := 0
			m := &Module{
				gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
				nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: hostname}},
				command: &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					t.Errorf("command ran: %q", a.Command)
					return &command.ExecuteCommandResult{}, nil
				}},
				createDirectoryImpl: func(_ workflow.Context, _ *Module, a *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
					directories++
					return nil, stop
				},
			}

			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, err := fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{config: &ClusterConfig{}, nodeID: NodeID("node-1")})
				return err
			})
			if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), wantErr) {
				t.Errorf("fieldDiagsGpuProdRunbook() error = %v, want %q", err, wantErr)
			}
			wantDirectories := 0
			if hostname == "" {
				wantDirectories = 1
			}
			if directories != wantDirectories {
				t.Errorf("directories created = %d, want %d", directories, wantDirectories)
			}
		})
	}
}

func TestFieldDiagsGpuSendsPathsAsArgs(t *testing.T) {
	t.Parallel()

	executor := &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		if strings.Contains(a.Command, "grep -qi") {
			return &command.ExecuteCommandResult{Stdout: "0"}, nil
		}
		return &command.ExecuteCommandResult{}, nil
	}}
	m := &Module{
		gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
		nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host1"}},
		command:            executor,
		filetransfer:       &recordingFiletransfer{},
		createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			return &CreateDirectoryResult{}, nil
		},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, _ = withTestID(ctx, "field-diagnostics-test")
		_, err := fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{config: &ClusterConfig{}, nodeID: NodeID("node-1")})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("fieldDiagsGpuProdRunbook() error = %v", err)
	}

	const logPath = "/tmp/logs/host1-240102-030405"
	const outputPath = "/tmp/logs/host1-240102-030405-fieldiag.out"
	for _, want := range []command.ExecuteCommandArgs{
		{
			Command: "sudo rsync -av --delete --exclude 'logs'",
			Args:    []string{"diagnostics.example.invalid::bundle/synthetic/", "/raid/scratch/FD/"},
			NodeID:  "node-1",
			Timeout: time.Hour,
		},
		{
			Command: `printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`,
			NodeID:  "node-1",
		},
		{
			Command: `sudo bash -c '(cd /raid/scratch/FD && exec /raid/scratch/FD/fieldiag.sh --gpufielddiag --skip_os_check --fail_on_first_error --log "$1" | tee "$2")' bash`,
			Args:    []string{logPath, outputPath},
			NodeID:  "node-1",
			Timeout: 11 * time.Hour,
		},
		{
			Command: `run() { grep -qi 'Final Result: PASS' "$1" && echo 0 || echo 1; }; run`,
			Args:    []string{outputPath},
			NodeID:  "node-1",
		},
	} {
		if !slices.ContainsFunc(executor.calls, func(got command.ExecuteCommandArgs) bool { return reflect.DeepEqual(got, want) }) {
			t.Errorf("no ExecuteCommand call %#v in %#v", want, executor.calls)
		}
	}
	removal := command.ExecuteCommandArgs{Command: "sudo rm -f /etc/modprobe.d/nvidia-disable.conf", NodeID: "node-1"}
	if last := executor.calls[len(executor.calls)-1]; !reflect.DeepEqual(last, removal) {
		t.Errorf("last ExecuteCommand call = %#v, want %#v", last, removal)
	}
}

func TestFieldDiagsGpuRequiresTestID(t *testing.T) {
	t.Parallel()

	uploader := &recordingFiletransfer{}
	m := &Module{
		gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
		nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host1"}},
		command:            &fieldDiagnosticsOrderExecutor{events: &[]string{}, gpu: true},
		filetransfer:       uploader,
		createDirectoryImpl: func(_ workflow.Context, _ *Module, _ *CreateDirectoryArgs) (*CreateDirectoryResult, error) {
			return &CreateDirectoryResult{}, nil
		},
	}

	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{
			config: &ClusterConfig{},
			nodeID: NodeID("node-1"),
		})
		return err
	})

	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), "test ID required for upload") {
		t.Fatalf("fieldDiagsGpuProdRunbook() error = %v, want missing test ID error", err)
	}
	if len(uploader.args) != 0 {
		t.Error("upload called without a test ID")
	}
}

func TestFieldDiagsGpuNvidiaDisableCleanup(t *testing.T) {
	t.Parallel()

	const write = `printf 'blacklist nvidia\ninstall nvidia /bin/false\n' | sudo tee /etc/modprobe.d/nvidia-disable.conf > /dev/null`
	const removal = "sudo rm -f /etc/modprobe.d/nvidia-disable.conf"
	// base's write, as the runbook built it before the change ID
	legacyWrite := fmt.Sprintf("sudo bash -c %s", fmt.Sprintf("echo -e %q | tee %s > /dev/null", "blacklist nvidia\ninstall nvidia /bin/false\n", "/etc/modprobe.d/nvidia-disable.conf"))
	if legacyGpuNvidiaDisableCommand != legacyWrite {
		t.Fatalf("legacyGpuNvidiaDisableCommand = %q, want base's %q", legacyGpuNvidiaDisableCommand, legacyWrite)
	}
	for _, tc := range []struct {
		name      string
		version   workflow.Version
		results   map[string]*command.ExecuteCommandResult
		cancel    bool
		wantWrite string
		wantErr   string
	}{
		{name: "diagnostics pass", version: 1, wantWrite: write},
		{name: "write exits non-zero", version: 1, results: map[string]*command.ExecuteCommandResult{write: {ExitCode: 1, Stderr: "read-only file system"}}, wantWrite: write, wantErr: "exit code 1"},
		{name: "removal exits non-zero", version: 1, results: map[string]*command.ExecuteCommandResult{removal: {ExitCode: 1, Stderr: "permission denied"}}, wantWrite: write, wantErr: "exit code 1"},
		{name: "workflow cancelled during diagnostics", version: 1, cancel: true, wantWrite: write, wantErr: "canceled"},
		{
			name: "history before the cleanup keeps the old write and its exit codes", version: workflow.DefaultVersion,
			results: map[string]*command.ExecuteCommandResult{legacyWrite: {ExitCode: 1}, removal: {ExitCode: 1}}, wantWrite: legacyWrite,
		},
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
				calls = append(calls, a.Command)
				if strings.Contains(a.Command, "fieldiag.sh") && tc.cancel {
					return nil, workflow.Sleep(ctx, time.Hour)
				}
				if result, ok := tc.results[a.Command]; ok {
					return result, nil
				}
				if strings.Contains(a.Command, "grep -qi") {
					return &command.ExecuteCommandResult{Stdout: "0"}, nil
				}
				return &command.ExecuteCommandResult{}, nil
			}}
			m := &Module{
				gpuFieldDiagSource: "diagnostics.example.invalid::bundle/synthetic",
				nodeRegistry:       &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "host1"}},
				command:            executor,
				filetransfer:       &recordingFiletransfer{},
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
				_, err = fieldDiagsGpuProdRunbook(ctx, m, &fieldDiagsGpuArgs{config: &ClusterConfig{}, nodeID: NodeID("node-1")})
				return nil
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("fieldDiagsGpuProdRunbook() error = %v, want %q", err, tc.wantErr)
			}
			if !slices.Contains(calls, tc.wantWrite) {
				t.Errorf("ExecuteCommand calls %q, want write %q", calls, tc.wantWrite)
			}
			if len(calls) == 0 || calls[len(calls)-1] != removal {
				t.Errorf("ExecuteCommand calls %q, want %q last", calls, removal)
			}
		})
	}
}
