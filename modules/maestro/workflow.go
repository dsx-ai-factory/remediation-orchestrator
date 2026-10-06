// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package maestro

import (
	"errors"
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	temporal_wf "go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
)

var ErrTimeout = errors.New("timed out")

type Workflow struct {
	Enabled bool
	Name    string
	Script  string

	activities workflowActivities
}

type workflowActivities struct {
	createPollerSignalFn signalstore.CreatePollerSignalFunc
	removePollerSignalFn signalstore.RemovePollerSignalFunc

	rt *scriptrt.Runtime
}

type (
	cancelWorkflowArgs struct {
		WorkflowID     string
		RunID          string
		TerminateAfter time.Duration
	}
	cancelWorkflowResult struct{}
)

func (wf *Workflow) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"name":    scriptrt.MakeStarValue("the name of the workflow", wf.Name),
		"script":  scriptrt.MakeStarValue("the script of the workflow", wf.Script),
		"enabled": scriptrt.MakeStarValue("whether the workflow is enabled", wf.Enabled),
		"wait_for_enabled": scriptrt.MakeStarFn(
			"Wait until this workflow is enabled.",
			[]scriptrt.Param{
				{Name: "timeout", Doc: "The timeout to wait for the workflow to be enabled.", Optional: true, Default: ""},
				{Name: "retry_timeout_fn", Doc: "A function that is called when the timeout is reached. It can accept the workflow and return True to continue waiting", Optional: true, Default: nil},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, timeout string, retryTimeoutFn *starlark.Function) error {
				if wf.Enabled {
					return nil
				}
				temporal_ctx, ok := scriptrt.TemporalWorkflowContextFromThread(t)
				if !ok {
					return errors.New("cannot call wait for enabled outside temporal workflow")
				}

				duration := time.Duration(60 * time.Second)
				var parseErr error
				if timeout != "" {
					duration, parseErr = time.ParseDuration(timeout)
					if parseErr != nil {
						return fmt.Errorf("parsing timeout '%s' as duration: %w", timeout, parseErr)
					}
				}

				for {
					if err := wf.WaitForEnabled(temporal_ctx, duration); errors.Is(err, ErrTimeout) && retryTimeoutFn != nil {
						if retryTimeoutFn.NumParams() > 1 {
							return fmt.Errorf("the retry handler can have at most one argument, the workflow, but %s, has %d arguments", retryTimeoutFn.Name(), retryTimeoutFn.NumParams())
						}

						var retryArgs starlark.Tuple
						if retryTimeoutFn.NumParams() == 1 {
							var argsErr error
							retryArgs, argsErr = scriptrt.MakeTuple(wf.activities.rt, []any{wf})
							if argsErr != nil {
								return fmt.Errorf("making arguments for retry handler: %w", argsErr)
							}
						}

						v, retryErr := starlark.Call(t, retryTimeoutFn, retryArgs, nil)
						if retryErr != nil {
							return fmt.Errorf("calling retry function: %w", retryErr)
						}
						retry, ok := v.(starlark.Bool)
						if !ok {
							return fmt.Errorf("got bad retry from retry handler '%v', expected boolean", v)
						}

						if !bool(retry) {
							return fmt.Errorf("timed out waiting for workflow to be enabled, not retrying: %w", err)
						}
					} else if err == nil {
						return nil
					} else {
						return fmt.Errorf("waiting for workflow to be enabled: %w", err)
					}
				}
			},
		),
	}
}

type WorkflowRun struct {
	WorkflowID  string
	RunID       string
	Name        string
	Script      string
	Status      string
	StartedAt   time.Time
	CompletedAt *time.Time

	cancelFn temporalutil.ExecuteActivityFunc[cancelWorkflowArgs, cancelWorkflowResult]
}

func (wfr *WorkflowRun) Attrs() scriptrt.StarDict {
	var completedAt any
	if wfr.CompletedAt != nil {
		completedAt = *wfr.CompletedAt
	}
	return scriptrt.StarDict{
		"workflow_id":  scriptrt.MakeStarValue("The Temporal workflow ID of the run.", wfr.WorkflowID),
		"run_id":       scriptrt.MakeStarValue("The Temporal run ID of the run.", wfr.RunID),
		"name":         scriptrt.MakeStarValue("The name of the workflow.", wfr.Name),
		"script":       scriptrt.MakeStarValue("The script the workflow belongs to.", wfr.Script),
		"status":       scriptrt.MakeStarValue("The current status of the run.", wfr.Status),
		"started_at":   scriptrt.MakeStarValue("When the run started.", wfr.StartedAt),
		"completed_at": scriptrt.MakeStarValue("When the run completed, or None if still running.", completedAt),
		"cancel": scriptrt.MakeStarFn(
			"Cancel this workflow run, terminating it forcefully after terminate_after elapses if it has not yet stopped.",
			[]scriptrt.Param{
				{Name: "terminate_after", Doc: "Duration string (e.g. '5m', '30s') after which the run is forcefully terminated if still running.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{},
			func(ctx temporal_wf.Context, terminateAfter string) error {
				var duration time.Duration
				if terminateAfter != "" {
					var err error
					duration, err = time.ParseDuration(terminateAfter)
					if err != nil {
						return fmt.Errorf("parsing terminate_after '%s' as duration: %w", terminateAfter, err)
					}
				}
				options := []temporalutil.ActivityOption{}
				if duration > 0 {
					options = append(options, temporalutil.WithActivityStartToCloseTimeout(duration+5*time.Second))
				}
				_, err := wfr.cancelFn(ctx, cancelWorkflowArgs{
					WorkflowID:     wfr.WorkflowID,
					RunID:          wfr.RunID,
					TerminateAfter: duration,
				}, options...).Get(ctx)
				return err
			},
		),
	}
}

func (wf *Workflow) WaitForEnabled(ctx temporal_wf.Context, timeout time.Duration) error {
	result, err := wf.activities.createPollerSignalFn(ctx, signalstore.CreatePollerSignalArgs{
		Metadata: map[string]any{
			"name":   wf.Name,
			"script": wf.Script,
		},
	}).Get(ctx)
	if err != nil {
		return fmt.Errorf("waiting for activity to finish: %w", err)
	}
	signalName := result.SignalName

	defer func() {
		_, _ = wf.activities.removePollerSignalFn(ctx, signalstore.RemoveSignalArgs{SignalName: signalName}).Get(ctx)
	}()

	// set default timeout
	if timeout <= 0 {
		timeout = time.Hour * 24 * 7
	}

	if ok, _ := temporal_wf.GetSignalChannel(ctx, signalName).ReceiveWithTimeout(ctx, timeout, nil); !ok {
		return ErrTimeout
	}
	return nil
}
