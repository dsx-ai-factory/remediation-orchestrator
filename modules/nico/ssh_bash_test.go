// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestSSHAddress(t *testing.T) {
	for _, tt := range []struct {
		host, want string
	}{
		{host: "node1", want: "node1:22"},
		{host: "node1:2222", want: "node1:2222"},
		{host: "10.0.0.5", want: "10.0.0.5:22"},
		{host: "10.0.0.5:22", want: "10.0.0.5:22"},
	} {
		if got := sshAddress(tt.host); got != tt.want {
			t.Errorf("sshAddress(%q) = %q, want %q", tt.host, got, tt.want)
		}
	}
}

func TestValidateSSHBashInput(t *testing.T) {
	for _, tt := range []struct {
		name, host, script string
		wantErr            bool
	}{
		{name: "valid", host: "node1", script: "true"},
		{name: "empty host", script: "true", wantErr: true},
		{name: "host with whitespace", host: "node 1", script: "true", wantErr: true},
		{name: "empty script", host: "node1", wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := validateSSHBashInput(tt.host, tt.script)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateSSHBashInput() error = %v, wantErr %t", err, tt.wantErr)
			}
		})
	}
}

func TestSSHDialOutcome(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{name: "success", want: sshDialOutcomeOpened},
		{name: "exhausted", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Retryable: true}, want: sshDialOutcomeExhausted},
		{name: "denied", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED}, want: sshDialOutcomeDenied},
		{name: "invalid request", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST}, want: sshDialOutcomeDenied},
		{name: "upstream unavailable", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, Retryable: true}, want: sshDialOutcomeUnavailable},
		{name: "route failure", err: errSSHRoute, want: sshDialOutcomeConfig},
		{name: "misconfiguration", err: errSSHConfig, want: sshDialOutcomeConfig},
		{name: "capability off", err: callhome.ErrCapabilityUnavailable, want: sshDialOutcomeConfig},
		{name: "session missing", err: callhome.ErrSessionNotFound, want: sshDialOutcomeUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := sshDialOutcome(tt.err); got != tt.want {
				t.Errorf("sshDialOutcome(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

// applicationErrorType returns the classified ApplicationError's type and
// whether Temporal would retry it under the registered policy.
func applicationErrorType(t *testing.T, err error) (string, bool) {
	t.Helper()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		t.Fatalf("error = %v, want a temporal ApplicationError", err)
	}
	return appErr.Type(), !appErr.NonRetryable()
}

func TestClassifySSHBashError(t *testing.T) {
	acts := &activities{}
	liveCtx, cancelLive := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancelLive)

	t.Run("cancellation wins over a latched transport error", func(t *testing.T) {
		// A workflow cancel tears the tunnel down, latching a transport error
		// at the same instant; reading the latch first would keep retrying and
		// the workflow-side cleanup would never run.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		conn := &tunnelConn{Conn: &faultyConn{}}
		conn.latch(errors.New("stream reset by teardown"))
		got := acts.classifySSHBashError(context.Canceled, canceledCtx, conn, 1)
		if !errors.Is(got, context.Canceled) {
			t.Errorf("classification = %v, want bare context.Canceled", got)
		}
	})

	t.Run("attempt deadline is the heartbeat", func(t *testing.T) {
		expiredCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		errType, retryable := applicationErrorType(t, acts.classifySSHBashError(errors.New("session torn down"), expiredCtx, nil, 1))
		if errType != nicoSSHCommandStillRunningErrorType || !retryable {
			t.Errorf("type = %s retryable = %t, want retryable %s", errType, retryable, nicoSSHCommandStillRunningErrorType)
		}
	})

	for _, tt := range []struct {
		name          string
		err           error
		conn          *tunnelConn
		wantType      string
		wantRetryable bool
	}{
		{name: "still running", err: sshexec.ErrCommandStillRunning, wantType: nicoSSHCommandStillRunningErrorType, wantRetryable: true},
		{name: "handshake timeout is a transport failure, not a running command", err: fmt.Errorf("SSH handshake with node1:22 timed out: %w", errSSHHandshakeTimeout), wantType: nicoSSHTransportErrorType, wantRetryable: true},
		{name: "tunnel stream closed mid-handshake", err: fmt.Errorf("SSH handshake failed: %w", callhome.ErrTunnelStreamClosed), wantType: nicoSSHTransportErrorType, wantRetryable: true},
		{name: "permission denied relay", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, Message: "target denied"}, wantType: nicoSSHConfigErrorType},
		{name: "capability unavailable", err: callhome.ErrCapabilityUnavailable, wantType: nicoSSHConfigErrorType},
		{name: "route failure", err: errSSHRoute, wantType: nicoSSHConfigErrorType},
		{name: "misconfiguration", err: errSSHConfig, wantType: nicoSSHConfigErrorType},
		{name: "session missing is a reconnect in progress", err: callhome.ErrSessionNotFound, wantType: nicoSSHTransportErrorType, wantRetryable: true},
		{name: "local session unavailable", err: callhome.ErrLocalSessionUnavailable, wantType: nicoSSHTransportErrorType, wantRetryable: true},
		{name: "executor misconfigured", err: sshexec.ErrInvalidConfiguration, wantType: nicoSSHConfigErrorType},
		{name: "user not in group", err: sshexec.ErrUserNotInGroup, wantType: nicoSSHConfigErrorType},
		{name: "management directory exists", err: sshexec.ErrManagementDirectoryAlreadyExists, wantType: nicoSSHConfigErrorType},
		{name: "management directory creation failed", err: sshexec.ErrManagementDirectoryCreationFailed, wantType: nicoSSHConfigErrorType},
		{name: "parent directory not writable", err: sshexec.ErrParentDirectoryNotWritable, wantType: nicoSSHConfigErrorType},
		{name: "process aborted", err: sshexec.ErrCommandProcessAborted, wantType: nicoSSHCommandFailedErrorType},
		{name: "anonymous failure without a latch", err: errors.New("session closed"), wantType: nicoSSHCommandFailedErrorType},
		{
			name: "anonymous failure with a latched transport death is retryable",
			err:  errors.New("ssh: session closed"),
			conn: func() *tunnelConn {
				conn := &tunnelConn{Conn: &faultyConn{}}
				conn.latch(errors.New("tunnel stream reset"))
				return conn
			}(),
			wantType:      nicoSSHTransportErrorType,
			wantRetryable: true,
		},
		{
			name: "anonymous failure with a latched terminal relay error stays permanent",
			err:  errors.New("ssh: session closed"),
			conn: func() *tunnelConn {
				conn := &tunnelConn{Conn: &faultyConn{}}
				conn.latch(&callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, Message: "target denied"})
				return conn
			}(),
			wantType: nicoSSHConfigErrorType,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			errType, retryable := applicationErrorType(t, acts.classifySSHBashError(tt.err, liveCtx, tt.conn, 1))
			if errType != tt.wantType || retryable != tt.wantRetryable {
				t.Errorf("type = %s retryable = %t, want %s retryable = %t", errType, retryable, tt.wantType, tt.wantRetryable)
			}
		})
	}

	t.Run("a retryable relay error passes through unflattened", func(t *testing.T) {
		relayErr := &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "too many tunnels", Retryable: true}
		got := acts.classifySSHBashError(relayErr, liveCtx, nil, 1)
		var passedThrough *callhome.RelayError
		if !errors.As(got, &passedThrough) || !passedThrough.Retryable {
			t.Errorf("classification = %v, want the retryable RelayError intact", got)
		}
	})
}

func TestSSHClientThroughTunnelTransportDeathIsRetryable(t *testing.T) {
	// The tunnel stream dies on the first read of the handshake. The dial
	// returns no conn, so the classifier must recover the transport provenance
	// from the error chain alone — the errSSHTransport stamp — and retry
	// instead of failing permanently.
	acts := &activities{
		halls:              []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		callHomeDispatcher: &recordingCallHomeDispatcher{tunnelConn: &faultyConn{readErr: errors.New("stream reset by peer")}},
		sshSigner:          newSigningCAKeySource(t),
		sshConfig:          &SSHConfig{ConnectTimeout: time.Second},
	}
	_, conn, _, err := acts.sshClientThroughTunnel(tunnelTestContext(t), "dh-agent", "node:22", "")
	if err == nil {
		t.Fatal("sshClientThroughTunnel() succeeded on a dead tunnel")
	}
	if conn != nil {
		t.Error("sshClientThroughTunnel() returned a conn on the failure branch")
	}
	liveCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	errType, retryable := applicationErrorType(t, acts.classifySSHBashError(err, liveCtx, nil, 1))
	if errType != nicoSSHTransportErrorType || !retryable {
		t.Errorf("type = %s retryable = %t, want retryable %s", errType, retryable, nicoSSHTransportErrorType)
	}
}

func TestSSHBashActivityRequiresConfiguration(t *testing.T) {
	acts := &activities{halls: []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}}}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(acts.SSHBashActivity)
	_, err := env.ExecuteActivity(acts.SSHBashActivity, SSHBashArgs{DataHall: "dh-agent", Host: "node1", Script: "true"})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHConfigErrorType || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable %s", err, nicoSSHConfigErrorType)
	}
}

func TestSSHBashActivityRejectsUnresolvedSecret(t *testing.T) {
	// No secrets are provided in the activity context, so the reference cannot
	// resolve; passing it through literally would export the reference text
	// onto the node.
	acts := &activities{
		halls:     []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		sshSigner: newSigningCAKeySource(t),
		sshConfig: &SSHConfig{},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(acts.SSHBashActivity)
	_, err := env.ExecuteActivity(acts.SSHBashActivity, SSHBashArgs{
		DataHall: "dh-agent", Host: "node1", Script: "true",
		Env: map[string]string{"TOKEN": "{secret:screening_token}"},
	})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHSecretNotFoundErrorType || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable %s", err, nicoSSHSecretNotFoundErrorType)
	}
}

func TestSSHBashActivityRefusesMissingHeartbeat(t *testing.T) {
	// The test activity environment registers no heartbeat timeout, which is
	// exactly the misregistration this guard exists for: without it the
	// attempt deadline lands in the past and the activity retries for the full
	// schedule-to-close without ever reaching the node.
	acts := &activities{
		halls:     []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		sshSigner: newSigningCAKeySource(t),
		sshConfig: &SSHConfig{},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(acts.SSHBashActivity)
	_, err := env.ExecuteActivity(acts.SSHBashActivity, SSHBashArgs{DataHall: "dh-agent", Host: "node1", Script: "true"})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHConfigErrorType || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable %s", err, nicoSSHConfigErrorType)
	}
	if !strings.Contains(appErr.Error(), "heartbeat") {
		t.Errorf("error = %v, want it to name the missing heartbeat timeout", appErr)
	}
}

func TestCancelSSHBashActivityRequiresExecutionHandle(t *testing.T) {
	acts := &activities{
		halls:     []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		sshSigner: newSigningCAKeySource(t),
		sshConfig: &SSHConfig{},
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(acts.CancelSSHBashActivity)
	_, err := env.ExecuteActivity(acts.CancelSSHBashActivity, CancelSSHBashArgs{DataHall: "dh-agent", Host: "node1"})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHCleanupFailedErrorType || !appErr.NonRetryable() {
		t.Fatalf("error = %v, want non-retryable %s", err, nicoSSHCleanupFailedErrorType)
	}
}

// sshBashWorkflowTestModule wires only the two activity dispatchers the
// cancellation driver needs; the test environment supplies the activity
// implementations by name.
func sshBashWorkflowTestModule() *Module {
	timeout := temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: time.Hour}
	return &Module{
		sshBashActFn: temporalutil.NewExecuteActivityFunc(
			"nico", "ssh_bash", func(context.Context, SSHBashArgs) (*SSHBashResult, error) { return nil, nil }, timeout,
		),
		cancelSSHBashActFn: temporalutil.NewExecuteActivityFunc(
			"nico", "cancel_ssh_bash", func(context.Context, CancelSSHBashArgs) (*CancelSSHBashResult, error) { return nil, nil }, timeout,
		),
	}
}

func TestExecuteSSHBashCleansUpOnCancellation(t *testing.T) {
	module := sshBashWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var attemptedHandle string
	environment.RegisterActivityWithOptions(
		func(ctx context.Context, args SSHBashArgs) (*SSHBashResult, error) {
			attemptedHandle = args.ExecutionHandle
			<-ctx.Done()
			return nil, ctx.Err()
		},
		activity.RegisterOptions{Name: "nico/ssh_bash"},
	)
	var cleanupArgs CancelSSHBashArgs
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args CancelSSHBashArgs) (*CancelSSHBashResult, error) {
			cleanupArgs = args
			return &CancelSSHBashResult{Outcome: sshexec.OutcomeTerminated}, nil
		},
		activity.RegisterOptions{Name: "nico/cancel_ssh_bash"},
	)
	environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := module.executeSSHBash(ctx, SSHBashArgs{
			DataHall: "dh-agent", Host: "node1", Script: "sleep 3600",
			KeepDescendantsAlive: true,
		})
		return err
	})

	if err := environment.GetWorkflowError(); err == nil || !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want cancellation", err)
	}
	if attemptedHandle == "" || cleanupArgs.ExecutionHandle != attemptedHandle {
		t.Fatalf("attempt handle = %q, cleanup handle = %q, want the same non-empty handle", attemptedHandle, cleanupArgs.ExecutionHandle)
	}
	if cleanupArgs.DataHall != "dh-agent" || cleanupArgs.Host != "node1" || !cleanupArgs.KeepDescendantsAlive {
		t.Errorf("cleanup args = %#v, want the attempt's routing and termination options", cleanupArgs)
	}
}

func TestExecuteSSHBashSurfacesCleanupFailure(t *testing.T) {
	module := sshBashWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.RegisterActivityWithOptions(
		func(ctx context.Context, _ SSHBashArgs) (*SSHBashResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		activity.RegisterOptions{Name: "nico/ssh_bash"},
	)
	environment.RegisterActivityWithOptions(
		func(context.Context, CancelSSHBashArgs) (*CancelSSHBashResult, error) {
			return nil, temporal.NewNonRetryableApplicationError("cleanup failed", nicoSSHCleanupFailedErrorType, nil)
		},
		activity.RegisterOptions{Name: "nico/cancel_ssh_bash"},
	)
	environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := module.executeSSHBash(ctx, SSHBashArgs{DataHall: "dh-agent", Host: "node1", Script: "true"})
		return err
	})

	err := environment.GetWorkflowError()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHCleanupFailedErrorType {
		t.Fatalf("workflow error = %v, want %s", err, nicoSSHCleanupFailedErrorType)
	}
	var details sshCleanupFailureDetails
	if detailsErr := appErr.Details(&details); detailsErr != nil {
		t.Fatalf("decode cleanup failure details: %v", detailsErr)
	}
	if details.ExecutionHandle == "" || !details.CancellationRequested {
		t.Fatalf("cleanup failure details = %#v, want the execution handle and cancellation provenance", details)
	}
}

func TestExecuteSSHBashDoesNotCleanUpOnOrdinaryFailure(t *testing.T) {
	module := sshBashWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.RegisterActivityWithOptions(
		func(context.Context, SSHBashArgs) (*SSHBashResult, error) {
			return nil, temporal.NewNonRetryableApplicationError("command process aborted", nicoSSHCommandFailedErrorType, nil)
		},
		activity.RegisterOptions{Name: "nico/ssh_bash"},
	)
	cleanupRan := false
	environment.RegisterActivityWithOptions(
		func(context.Context, CancelSSHBashArgs) (*CancelSSHBashResult, error) {
			cleanupRan = true
			return &CancelSSHBashResult{Outcome: sshexec.OutcomeNoProcess}, nil
		},
		activity.RegisterOptions{Name: "nico/cancel_ssh_bash"},
	)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := module.executeSSHBash(ctx, SSHBashArgs{DataHall: "dh-agent", Host: "node1", Script: "true"})
		return err
	})

	err := environment.GetWorkflowError()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHCommandFailedErrorType {
		t.Fatalf("workflow error = %v, want %s", err, nicoSSHCommandFailedErrorType)
	}
	if cleanupRan {
		t.Error("cleanup ran on an ordinary activity failure; it is reserved for cancellation")
	}
}

func TestSSHBashBindingPassesArgs(t *testing.T) {
	mod := newRoutingModule(t)
	var got SSHBashArgs
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(_ context.Context, args SSHBashArgs) (*SSHBashResult, error) {
		got = args
		return &SSHBashResult{Stdout: "ok", ExitCode: 0}, nil
	}, activity.RegisterOptions{Name: "nico/ssh_bash"})
	call := `nico.ssh_bash("dh-direct", "node1", "echo hi", env={"A": "1"}, timeout="5m", keep_descendants_alive=True)`
	if err := runRoutingScript(t, mod, env, call); err != nil {
		t.Fatalf("binding failed: %v", err)
	}
	if got.DataHall != "dh-direct" || got.Host != "node1" || got.Script != "echo hi" ||
		got.Env["A"] != "1" || got.Timeout != 5*time.Minute || !got.KeepDescendantsAlive {
		t.Errorf("activity args = %#v", got)
	}
	if got.ExecutionHandle == "" {
		t.Error("the binding did not mint an execution handle")
	}
}

func TestSSHBashBindingRefusesInvalidInput(t *testing.T) {
	for _, tt := range []struct {
		name, call, wantSubstring string
	}{
		{name: "empty script", call: `nico.ssh_bash("dh-direct", "node1", "")`, wantSubstring: "script is required"},
		{name: "empty host", call: `nico.ssh_bash("dh-direct", "", "true")`, wantSubstring: "host is required"},
		{name: "bad timeout", call: `nico.ssh_bash("dh-direct", "node1", "true", timeout="soon")`, wantSubstring: "invalid timeout"},
		{name: "script-chosen principal is refused", call: `nico.ssh_bash("dh-direct", "node1", "true", username="root")`, wantSubstring: "username"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mod := newRoutingModule(t)
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(func(context.Context, SSHBashArgs) (*SSHBashResult, error) {
				t.Error("the activity ran despite invalid input")
				return nil, nil
			}, activity.RegisterOptions{Name: "nico/ssh_bash"})
			err := runRoutingScript(t, mod, env, tt.call)
			if err == nil || !strings.Contains(err.Error(), tt.wantSubstring) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantSubstring)
			}
		})
	}
}

// failingDispatcher refuses every tunnel with a retryable relay error, the way
// an Agent reports a node it cannot reach.
type failingDispatcher struct{}

func (failingDispatcher) REST(context.Context, callhome.SessionKey, *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	return nil, errors.New("not served in this test")
}

func (failingDispatcher) GRPC(context.Context, callhome.SessionKey, *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	return nil, errors.New("not served in this test")
}

func (failingDispatcher) OpenTunnel(context.Context, callhome.SessionKey, string) (net.Conn, error) {
	return nil, &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, Message: "node unreachable", Retryable: true}
}

func TestSSHBashActivityUnreachableNodeExhaustsContactBudget(t *testing.T) {
	// Every dial fails retryably, so without the contact budget the activity
	// would poll an unreachable node for the full 72 hour schedule-to-close.
	// Zero makes the budget expire on the first failed dial: the test clock
	// runs ahead of real time, so a real duration could never elapse.
	restoreBudget := sshContactBudget
	sshContactBudget = 0
	t.Cleanup(func() { sshContactBudget = restoreBudget })

	acts := &activities{
		halls:              []dataHallEntry{{cluster: "dh-agent", siteID: "site-agent", agentCallHome: true}},
		callHomeDispatcher: failingDispatcher{},
		sshSigner:          newSigningCAKeySource(t),
		sshConfig:          &SSHConfig{ConnectTimeout: time.Second, CommandRetryWait: 50 * time.Millisecond},
	}
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.SetWorkerOptions(temporalworker.Options{
		BackgroundActivityContext: tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.NewString()),
	})
	environment.RegisterActivityWithOptions(acts.SSHBashActivity, activity.RegisterOptions{Name: "nico/ssh_bash"})
	module := &Module{
		sshBashActFn: temporalutil.NewExecuteActivityFunc(
			"nico", "ssh_bash", acts.SSHBashActivity,
			temporalutil.Timeout{StartToClose: 60 * time.Hour, ScheduleToClose: 72 * time.Hour, HeartbeatTimeout: 3 * time.Minute},
			temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
				InitialInterval:        time.Second,
				MaximumInterval:        time.Second,
				NonRetryableErrorTypes: []string{nicoSSHNodeUnreachableErrorType},
			}),
		),
	}
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := module.executeSSHBash(ctx, SSHBashArgs{DataHall: "dh-agent", Host: "node1", Script: "true"})
		return err
	})
	err := environment.GetWorkflowError()
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != nicoSSHNodeUnreachableErrorType || !appErr.NonRetryable() {
		t.Fatalf("workflow error = %v, want non-retryable %s", err, nicoSSHNodeUnreachableErrorType)
	}
}

func TestNodeUnreachableDialError(t *testing.T) {
	// Only failures the node can be blamed for may consume the contact budget.
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "agent cannot reach the node", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, Retryable: true}, want: true},
		{name: "node accepted tcp but never spoke ssh", err: fmt.Errorf("handshake: %w", errSSHHandshakeTimeout), want: true},
		{name: "agent slot exhaustion is not the node's fault", err: &callhome.RelayError{Code: callhomev1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Retryable: true}, want: false},
		{name: "agent mid reconnect is not the node's fault", err: callhome.ErrSessionNotFound, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := nodeUnreachableDialError(tt.err); got != tt.want {
				t.Errorf("nodeUnreachableDialError(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}
