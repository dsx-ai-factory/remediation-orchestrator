// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/secrets"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// registerSSHActivities registers the SSH activities. The CA-key activity has
// no Starlark binding: only the screening operating system reconciler needs
// it. Its retry policy stays the uncapped default because classifySSHError
// already ends runs that no retry can fix.
func (m *Module) registerSSHActivities(w worker.Worker, moduleName string) {
	m.fetchSSHUserCAPublicKeyActFn = temporalutil.RegisterActivity(
		w, moduleName, "fetch_ssh_user_ca_public_key",
		m.activities.FetchSSHUserCAPublicKeyActivity, temporalutil.DefaultFastTimeout,
	)
	// Long budget, short heartbeat: a still-running command fails retryably
	// and the next attempt reattaches, for up to 72 hours. Each attempt signs
	// a Vault certificate and opens an Agent tunnel, so the retry intervals
	// below pace that polling: 10 seconds after a short command, backing off
	// to one dial every 2 minutes for a long one.
	sshBashTimeout := temporalutil.Timeout{
		StartToClose:     60 * time.Hour,
		ScheduleToClose:  72 * time.Hour,
		HeartbeatTimeout: 3 * time.Minute,
	}
	m.sshBashActFn = temporalutil.RegisterActivity(
		w, moduleName, "ssh_bash", m.activities.SSHBashActivity,
		sshBashTimeout,
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
			InitialInterval: 10 * time.Second,
			MaximumInterval: 2 * time.Minute,
			NonRetryableErrorTypes: []string{
				nicoSSHConfigErrorType, nicoSSHVaultErrorType,
				nicoSSHCommandFailedErrorType, nicoSSHUserTimeoutErrorType,
				nicoSSHSecretNotFoundErrorType, nicoSSHNodeUnreachableErrorType,
			},
		}),
	)
	m.cancelSSHBashActFn = temporalutil.RegisterActivity(
		w, moduleName, "cancel_ssh_bash", m.activities.CancelSSHBashActivity,
		temporalutil.Timeout{StartToClose: 90 * time.Second, ScheduleToClose: 3 * time.Minute},
	)
}

func newNicoSSHExecutionHandle(ctx workflow.Context) (string, error) {
	encoded := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return uuid.NewString()
	})
	var handle string
	if err := encoded.Get(&handle); err != nil {
		return "", fmt.Errorf("decode SSH execution handle: %w", err)
	}
	return handle, nil
}

// waitForActivityCancellation makes a canceled workflow wait for the ssh_bash
// attempt to fully stop before cleanup runs. Without it, cleanup could start
// while the attempt is still mid-launch, and the kill script would see a
// half-created management directory instead of a settled one.
func waitForActivityCancellation(options *workflow.ActivityOptions) {
	options.WaitForCancellation = true
}

// executeSSHBash drives the ssh_bash activity and, on workflow cancellation,
// kills the detached remote process group from a disconnected context. No
// workflow.GetVersion gate: this binding has no recorded histories. The call
// is tracked as a compensation: when a script workflow that retires on a
// restart has cancelled the context the call runs in, such as its on_cancel
// handler's, it waits, for a bounded time, for this cleanup before it
// continues as new. Only that cleanup, of a command this call started, passes
// its command fence.
func (m *Module) executeSSHBash(ctx workflow.Context, args SSHBashArgs) (*SSHBashResult, error) {
	// A run whose command fence refuses, such as one that retired while this
	// call waited, starts no command, so it has nothing to clean up either.
	// Nothing yields between this check and the ssh_bash activity's command.
	if err := temporalutil.CheckCommand(ctx); err != nil {
		return nil, err
	}
	executionHandle, err := newNicoSSHExecutionHandle(ctx)
	if err != nil {
		return nil, err
	}
	args.ExecutionHandle = executionHandle
	ctx, release := temporalutil.TrackCompensation(ctx)
	defer release()
	result, err := m.sshBashActFn(ctx, args, waitForActivityCancellation).Get(ctx)
	if err == nil {
		return result, nil
	}
	if !temporal.IsCanceledError(err) && !temporal.IsCanceledError(ctx.Err()) {
		return nil, err
	}

	cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
	cleanupCtx = temporalutil.WithTrustedCleanup(cleanupCtx)
	cleanupResult, cleanupErr := m.cancelSSHBashActFn(cleanupCtx, CancelSSHBashArgs{
		DataHall:             args.DataHall,
		Host:                 args.Host,
		ExecutionHandle:      executionHandle,
		KeepDescendantsAlive: args.KeepDescendantsAlive,
	}).Get(cleanupCtx)
	if cleanupErr != nil {
		workflow.GetLogger(ctx).Error("nico SSH cancellation cleanup failed",
			"execution_handle", executionHandle,
			"error", cleanupErr,
		)
		return nil, temporal.NewNonRetryableApplicationError(
			"nico SSH cancellation cleanup failed", nicoSSHCleanupFailedErrorType, cleanupErr,
			sshCleanupFailureDetails{
				ExecutionHandle:       executionHandle,
				FailureType:           nicoSSHCleanupFailedErrorType,
				CancellationRequested: true,
			})
	}
	workflow.GetLogger(ctx).Info("nico SSH cancellation cleanup completed",
		"execution_handle", executionHandle,
		"outcome", cleanupResult.Outcome,
	)
	return nil, ctx.Err()
}

func sshStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("Result of nico.ssh_bash()", &SSHBashResult{}),
	}
}

// validateSSHBashInput refuses bad inputs before anything is recorded in
// workflow history.
func validateSSHBashInput(host, script string) error {
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("host is required")
	}
	if strings.ContainsAny(host, " \t\n\r") {
		return fmt.Errorf("host %q must not contain whitespace", host)
	}
	if script == "" {
		return fmt.Errorf("script is required")
	}
	return nil
}

func (m *Module) addSSHBindings(dict scriptrt.StarDict) {
	dict["ssh_bash"] = scriptrt.MakeStarFn(
		"Run a bash script over SSH on a node in one data hall, through that data "+
			"hall's Agent, as the configured SSH user. Each poll attempt has Vault sign a "+
			"throwaway certificate. A retry reattaches to the running command rather "+
			"than starting it again.\n\n"+
			"Example:\n\n"+
			"    result = nico.ssh_bash(\"dh1\", \"10.0.0.5\", \"nvidia-smi -L\", timeout=\"10m\")\n"+
			"    if result.exit_code != 0:\n"+
			"        fail(\"GPU enumeration failed: \" + result.stderr)\n"+
			"    gpu_lines = result.stdout.splitlines()",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "host", Doc: "Node hostname or IP; host:port is accepted and the port defaults to 22."},
			{Name: "script", Doc: "Bash script, passed to the remote shell on stdin."},
			{Name: "env", Doc: "Environment variables exported before the script runs. Values may be secret references, which are resolved activity-side.", Optional: true, Default: map[string]string{}},
			{Name: "timeout", Doc: `Bound on the remote command, e.g. "5m". It terminates the command on expiry.`, Optional: true, Default: ""},
			{Name: "keep_descendants_alive", Doc: "Leave spawned descendants running when the timeout fires.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "result", Doc: "SSHBashResult with .stdout, .stderr, .exit_code. A non-zero exit code is data, not an error."},
		},
		func(ctx workflow.Context, dataHall, host, script string, env map[string]string,
			timeout string, keepDescendantsAlive bool,
		) (*SSHBashResult, error) {
			if err := validateSSHBashInput(host, script); err != nil {
				return nil, err
			}
			var timeoutDuration time.Duration
			if timeout != "" {
				var err error
				timeoutDuration, err = time.ParseDuration(timeout)
				if err != nil {
					return nil, fmt.Errorf("invalid timeout format: %w", err)
				}
			}
			// Provision referenced secrets workflow-side; without this the
			// activity's resolver has nothing to read.
			if secretNames := secrets.NamesFromEnvironment(env); len(secretNames) > 0 {
				ctx = secrets.Provide(ctx, secretNames)
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.executeSSHBash(ctx, SSHBashArgs{
				DataHall:             dataHall,
				Host:                 host,
				Script:               script,
				Env:                  env,
				Timeout:              timeoutDuration,
				KeepDescendantsAlive: keepDescendantsAlive,
			})
			if err != nil {
				return nil, fmt.Errorf("ssh_bash activity failed: %w", err)
			}
			return result, nil
		},
	)
}
