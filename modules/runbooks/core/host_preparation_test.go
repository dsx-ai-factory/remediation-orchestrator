// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

type hostPreparationExecutor struct {
	*commandtest.MockCommandExecutor
	execute func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error)
}

func (e *hostPreparationExecutor) ExecuteCommand(ctx workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	return e.execute(ctx, a)
}

func hostPreparationCommandExecutor(f func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error)) command.CommandExecutor {
	return &hostPreparationExecutor{MockCommandExecutor: commandtest.NewMockCommandExecutor(nil), execute: f}
}

func TestHostPublicControlSelection(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		names     []string
		want, err string
	}{
		{"absent", nil, "", "no control hostnames in configuration"},
		{"empty", []string{}, "", "no valid control host found"},
		{"no viable", []string{"missing", "command-error", "malformed", "wrong"}, "", "no valid control host found"},
		{"nonzero matching stdout", []string{"nonzero"}, "nonzero", ""},
		{"configured order", []string{"missing", "command-error", "malformed", "wrong", "selected", "unused"}, "selected", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var looked, called []string
			lookup := func(_ workflow.Context, name string) (*noderegistry.DatacenterNode, error) {
				looked = append(looked, name)
				if name == "missing" {
					return nil, fmt.Errorf("missing resource")
				}
				return &noderegistry.DatacenterNode{DatacenterNodeID: name, Hostname: name}, nil
			}
			executor := hostPreparationCommandExecutor(func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				called = append(called, a.NodeID)
				if !reflect.DeepEqual(a, command.ExecuteCommandArgs{NodeID: a.NodeID, Command: "ip", Args: []string{"--json", "route"}}) {
					t.Errorf("invocation=%+v", a)
				}
				if a.NodeID == "command-error" {
					return nil, fmt.Errorf("probe failed")
				}
				out := `[{"dst":"198.51.100.0/24"}]`
				if a.NodeID == "malformed" {
					out = "{"
				}
				if a.NodeID == "wrong" {
					out = `[{"dst":"198.51.100.0/25"},{"dst":"default"}]`
				}
				exit := 0
				if a.NodeID == "nonzero" {
					exit = 1
				}
				return &command.ExecuteCommandResult{Stdout: out, ExitCode: exit}, nil
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) (string, error) {
				r, err := SelectControlHost(ctx, tt.names, func() string { return "198.51.100.0/24" }, lookup, executor)
				if err != nil {
					return "", err
				}
				return r.Hostname, nil
			})
			if !env.IsWorkflowCompleted() {
				t.Fatal("workflow incomplete")
			}
			err := env.GetWorkflowError()
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if err := env.GetWorkflowResult(&got); err != nil || got != tt.want {
				t.Fatalf("got=%s err=%v", got, err)
			}
			if tt.name == "nonzero matching stdout" {
				if !reflect.DeepEqual(looked, []string{"nonzero"}) || !reflect.DeepEqual(called, looked) {
					t.Fatalf("lookups=%v commands=%v", looked, called)
				}
				return
			}
			if !reflect.DeepEqual(looked, []string{"missing", "command-error", "malformed", "wrong", "selected"}) || !reflect.DeepEqual(called, looked[1:]) {
				t.Fatalf("lookups=%v commands=%v", looked, called)
			}
		})
	}
}

func TestHostPublicDirectoryParity(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{workflow.DefaultVersion, 1} {
		for _, group := range []string{"", "operators"} {
			for _, failure := range []string{"success", "exit", "transport", "cancel"} {
				t.Run(fmt.Sprintf("%d/%q/%s", version, group, failure), func(t *testing.T) {
					env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
					env.OnGetVersion("runbooks-directory-creation-method", workflow.DefaultVersion, workflow.Version(1)).Return(version).Once()
					cause := errors.New("transport failed")
					if failure == "cancel" {
						cause = temporal.NewCanceledError("stopped")
					}
					calls := 0
					executor := hostPreparationCommandExecutor(func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						calls++
						want := command.ExecuteCommandArgs{NodeID: "node-1", Command: "sudo", Args: []string{"install", "-d", "-o", "$USER", "-g", group, "-m", "775", "/tmp/operator-test"}}
						if version == workflow.DefaultVersion {
							want.Args = []string{"mkdir", "-p", "/tmp/operator-test/"}
						}
						if !reflect.DeepEqual(a, want) {
							t.Errorf("command=%+v want=%+v", a, want)
						}
						if failure == "transport" || failure == "cancel" {
							return nil, cause
						}
						exit := 0
						if failure == "exit" {
							exit = 7
						}
						return &command.ExecuteCommandResult{ExitCode: exit, Stderr: "denied"}, nil
					})
					env.ExecuteWorkflow(func(ctx workflow.Context) error {
						err := CreateDirectory(ctx, executor, "node-1", "/tmp/operator-test", group)
						want := ""
						if failure == "transport" || failure == "cancel" {
							if version == workflow.DefaultVersion {
								want = "failed to create directory /tmp/operator-test: " + cause.Error()
							} else {
								want = "failed to execute command to create directory /tmp/operator-test using install: " + cause.Error()
							}
							if !errors.Is(err, cause) {
								t.Errorf("lost error identity: %v", err)
							}
						}
						if failure == "exit" && version == 1 {
							want = "command to create directory /tmp/operator-test failed with exit code 7 and stderr: denied"
						}
						got := ""
						if err != nil {
							got = err.Error()
						}
						if got != want {
							t.Errorf("error=%q want=%q", got, want)
						}
						return nil
					})
					if err := env.GetWorkflowError(); err != nil {
						t.Fatal(err)
					}
					if calls != 1 {
						t.Fatalf("calls=%d", calls)
					}
					env.AssertExpectations(t)
				})
			}
		}
	}
}

func TestHostPublicPresenceParity(t *testing.T) {
	t.Parallel()
	for _, failure := range []string{"success", "exit", "transport", "cancel"} {
		t.Run(failure, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			cause := errors.New("transport failed")
			if failure == "cancel" {
				cause = temporal.NewCanceledError("stopped")
			}
			calls := 0
			executor := hostPreparationCommandExecutor(func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				calls++
				if !reflect.DeepEqual(a, command.ExecuteCommandArgs{NodeID: "node-1", Command: "echo test"}) {
					t.Errorf("command=%+v", a)
				}
				if failure == "transport" || failure == "cancel" {
					return nil, cause
				}
				exit := 0
				if failure == "exit" {
					exit = 7
				}
				return &command.ExecuteCommandResult{ExitCode: exit}, nil
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				err := ValidateHostPresent(ctx, executor, "node-1")
				want := ""
				if failure == "exit" {
					want = "test command failed with exit code 7"
				}
				if failure == "transport" || failure == "cancel" {
					want = "failed to execute command: " + cause.Error()
					if !errors.Is(err, cause) {
						t.Errorf("lost error identity: %v", err)
					}
				}
				got := ""
				if err != nil {
					got = err.Error()
				}
				if got != want {
					t.Errorf("error=%q want=%q", got, want)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
}

func TestHostPublicRouteReadTiming(t *testing.T) {
	t.Parallel()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	route := "198.51.100.0/25"
	executor := hostPreparationCommandExecutor(func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		route = "198.51.100.0/24"
		return &command.ExecuteCommandResult{Stdout: `[{"dst":"198.51.100.0/24"}]`}, nil
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		node, err := SelectControlHost(ctx, []string{"node-1"}, func() string { return route }, func(_ workflow.Context, name string) (*noderegistry.DatacenterNode, error) {
			return &noderegistry.DatacenterNode{DatacenterNodeID: name}, nil
		}, executor)
		if err != nil {
			return err
		}
		if node.DatacenterNodeID != "node-1" {
			t.Errorf("node=%v", node)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
