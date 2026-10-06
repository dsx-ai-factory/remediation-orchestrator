// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package enroot

import (
	"fmt"
	"path"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
)

// Run keeps retry and upload policy caller-owned while hiding the Enroot shell protocol.
func (m *Module) Run(ctx workflow.Context, request RunRequest) (RunResult, error) {
	// Reject missing dependencies before recording replay-visible workflow state.
	if m == nil {
		return RunResult{}, fmt.Errorf("enroot module is required")
	}
	if m.command == nil {
		return RunResult{}, fmt.Errorf("command module is not configured")
	}
	request.OutputRoot = strings.TrimSpace(request.OutputRoot)
	if request.OutputRoot == "" {
		request.OutputRoot = defaultOutputRoot
	}
	if request.RetryPolicy.MaximumAttempts == 0 {
		request.RetryPolicy.MaximumAttempts = 1
	}
	if request.RetryPolicy.BackoffFactor == 0 {
		request.RetryPolicy.BackoffFactor = 1
	}
	if request.RetryPolicy.Execution.MaximumAttempts == 0 {
		request.RetryPolicy.Execution.MaximumAttempts = 1
	}
	if err := validateRunRequest(request); err != nil {
		return RunResult{}, err
	}
	timeoutPolicy, err := m.snapshotAttemptTimeoutPolicy(ctx)
	if err != nil {
		return RunResult{}, err
	}
	if _, _, _, _, deriveErr := deriveAttemptTimeouts(request.Timeout, timeoutPolicy.ImageImportTimeout, timeoutPolicy.ImportRetryAllowance); deriveErr != nil {
		return RunResult{}, deriveErr
	}
	// Share one replay-stable identity across every attempt, upload, and cleanup.
	paths, err := newRunPaths(ctx, request.OutputRoot)
	if err != nil {
		return RunResult{}, err
	}

	outerDelay := request.RetryPolicy.InitialInterval
	maximumExecutions := request.RetryPolicy.MaximumAttempts * request.RetryPolicy.Execution.MaximumAttempts
	attempts := make([]Attempt, 0, maximumExecutions)
	var final RunResult
	var finalTransportError error
	physicalAttempt := uint(0)
	// Keep short producer-directed retries inside each group so callers can use a
	// slower category-filtered policy for transport and infrastructure recovery.
	for group := uint(1); group <= request.RetryPolicy.MaximumAttempts; group++ {
		for execution := uint(1); execution <= request.RetryPolicy.Execution.MaximumAttempts; execution++ {
			physicalAttempt++
			started := workflow.Now(ctx)
			result, executeErr := m.executeAttempt(ctx, request, paths, physicalAttempt, timeoutPolicy)
			duration := workflow.Now(ctx).Sub(started)
			if executeErr != nil {
				attempts = append(attempts, Attempt{
					Number:    physicalAttempt,
					Result:    ResultFail,
					Category:  CategoryTransport,
					Message:   "container command request failed",
					Retryable: group < request.RetryPolicy.MaximumAttempts,
					Duration:  duration,
				})
				finalTransportError = executeErr
				break
			}
			finalTransportError = nil
			attempts = append(attempts, Attempt{
				Number:    physicalAttempt,
				Result:    result.Result,
				Category:  result.Category,
				Message:   result.Message,
				Retryable: result.Retryable,
				ExitCode:  result.ExitCode,
				Duration:  duration,
			})
			final = result
			if !shouldRetryExecution(result) || execution == request.RetryPolicy.Execution.MaximumAttempts {
				break
			}
			if request.RetryPolicy.Execution.Interval > 0 {
				if err := workflow.Sleep(ctx, request.RetryPolicy.Execution.Interval); err != nil {
					return RunResult{}, fmt.Errorf("waiting to retry container execution: %w", err)
				}
			}
		}

		if finalTransportError != nil {
			if group == request.RetryPolicy.MaximumAttempts {
				workflow.GetLogger(ctx).Warn(
					"Container run retained node-local files after transport failure",
					"run_directory", path.Dir(paths.logDirectory),
				)
				return RunResult{}, fmt.Errorf("container attempt %d: %w", physicalAttempt, finalTransportError)
			}
		} else if !shouldRetry(final, request.RetryPolicy) || group == request.RetryPolicy.MaximumAttempts {
			break
		}
		if outerDelay > 0 {
			if err := workflow.Sleep(ctx, outerDelay); err != nil {
				return RunResult{}, fmt.Errorf("waiting to retry container run: %w", err)
			}
		}
		outerDelay = nextRetryDelay(outerDelay, request.RetryPolicy.BackoffFactor)
	}
	if finalTransportError != nil {
		return RunResult{}, finalTransportError
	}
	// Bound workflow history before deciding whether node-local diagnostics can
	// be removed; a failed upload retains them for later recovery.
	final.Attempts = attempts
	uploadReady := true
	if request.RunAsRoot && request.LogUploadPrefix != "" && m.filetransfer != nil {
		if err := m.prepareRootOutputForUpload(ctx, request.NodeID, paths); err != nil {
			uploadReady = false
			workflow.GetLogger(ctx).Warn("Container logs were not prepared for upload", "error", err)
			final.LogUpload = LogUploadResult{Attempted: true, Message: "container log preparation failed"}
		}
	}
	if uploadReady {
		final.LogUpload = m.uploadLogs(ctx, request, paths)
	}
	final = boundRunResult(final)
	if request.LogUploadPrefix == "" || final.LogUpload.Message == "" {
		m.bestEffortCleanup(ctx, request.NodeID, paths, uint(len(attempts)), request.RunAsRoot)
	}
	return final, nil
}

// Keep one logical run deterministic when module configuration changes between replays.
func (m *Module) snapshotAttemptTimeoutPolicy(ctx workflow.Context) (attemptTimeoutPolicy, error) {
	var policy attemptTimeoutPolicy
	if err := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return attemptTimeoutPolicy{
			ImageImportTimeout:   m.imageImportTimeout,
			ImportRetryAllowance: m.importRetryAllowance,
		}
	}).Get(&policy); err != nil {
		return attemptTimeoutPolicy{}, fmt.Errorf("recording enroot timeout policy: %w", err)
	}
	return policy, nil
}

// Treat producer opt-in as sufficient for short repeated executions; the
// caller's category allowlist applies only after this inner budget is spent.
func shouldRetryExecution(result RunResult) bool {
	return result.Result == ResultFail && result.executionRetryable
}

// Saturate before float-to-duration conversion so an overflowing backoff can
// never wrap negative and turn later retries into a hot loop.
func nextRetryDelay(delay time.Duration, factor float64) time.Duration {
	const maximumDuration = time.Duration(1<<63 - 1)
	if delay <= 0 || factor <= 1 {
		return delay
	}
	next := float64(delay) * factor
	if next >= float64(maximumDuration) {
		return maximumDuration
	}
	return time.Duration(next)
}

// Require both producer opt-in and caller policy so diagnostic results do not
// silently inherit infrastructure retry behavior.
func shouldRetry(result RunResult, policy RetryPolicy) bool {
	if result.Result != ResultFail || !result.Retryable {
		return false
	}
	for _, category := range policy.RetryableCategories {
		if category == "*" || category == result.Category || strings.HasSuffix(category, "*") && strings.HasPrefix(result.Category, strings.TrimSuffix(category, "*")) {
			return true
		}
	}
	return false
}

// Keep upload failure separate from the primary container result while using
// only the public filetransfer contract for storage policy.
func (m *Module) uploadLogs(ctx workflow.Context, request RunRequest, paths runPaths) LogUploadResult {
	if request.LogUploadPrefix == "" {
		return LogUploadResult{}
	}
	result := LogUploadResult{Attempted: true}
	if m.filetransfer == nil {
		result.Message = "filetransfer module is not configured"
		workflow.GetLogger(ctx).Warn("Container logs were not uploaded", "reason", result.Message)
		return result
	}
	if err := m.filetransfer.UploadDirectory(ctx, filetransfer.UploadDirectoryArgs{
		NodeID:            request.NodeID,
		Directory:         paths.logDirectory,
		Prefix:            request.LogUploadPrefix,
		ClearAfterSuccess: false,
	}); err != nil {
		result.Message = "container log upload failed"
		workflow.GetLogger(ctx).Warn("Container logs were not uploaded", "error", err)
	}
	return result
}
