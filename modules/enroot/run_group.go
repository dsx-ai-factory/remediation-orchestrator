// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package enroot

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"
)

type groupOutcome struct {
	result          RunResult
	attempts        []Attempt
	transportError  error
	remoteAttempted bool
}

// Share the group budget at dispatch and retry boundaries without imposing a
// wall-clock deadline on queued commands. Only Run decides whether the final
// group outcome warrants a slower outer retry.
func (m *Module) runGroup(ctx workflow.Context, request RunRequest, paths runPaths, group, attemptOffset uint, plan attemptPlan) (groupOutcome, error) {
	var outcome groupOutcome
	groupStarted := workflow.Now(ctx)
	for execution := uint(1); execution <= request.RetryPolicy.Execution.MaximumAttempts; execution++ {
		attemptRequest := request
		if groupTimeout := request.RetryPolicy.Execution.GroupTimeout; groupTimeout > 0 {
			remaining := groupTimeout - workflow.Now(ctx).Sub(groupStarted)
			if remaining < time.Second {
				break
			}
			if remaining < attemptRequest.Timeout {
				attemptRequest.Timeout = remaining
			}
			plan.commandTimeoutLimit = remaining
		}
		canDispatch, err := attemptCanDispatch(attemptRequest, plan)
		if err != nil {
			return groupOutcome{}, err
		}
		if !canDispatch && len(outcome.attempts) > 0 {
			break
		}
		number := attemptOffset + uint(len(outcome.attempts)) + 1
		started := workflow.Now(ctx)
		result := attemptDeadlineResult()
		if canDispatch {
			var dispatched bool
			result, dispatched, err = m.executeAttempt(ctx, attemptRequest, paths, number, plan)
			outcome.remoteAttempted = outcome.remoteAttempted || dispatched
		}
		duration := workflow.Now(ctx).Sub(started)
		if err != nil {
			outcome.attempts = append(outcome.attempts, Attempt{
				Number:    number,
				Group:     group,
				Execution: execution,
				Result:    ResultFail,
				Source:    ResultSourceRuntime,
				Category:  CategoryTransport,
				Message:   "container command request failed",
				Retryable: group < request.RetryPolicy.MaximumAttempts,
				Duration:  duration,
			})
			outcome.transportError = err
			break
		}
		outcome.attempts = append(outcome.attempts, Attempt{
			Number:    number,
			Group:     group,
			Execution: execution,
			Result:    result.Result,
			Source:    result.Source,
			Category:  result.Category,
			Message:   result.Message,
			Retryable: result.Retryable,
			ExitCode:  result.ExitCode,
			Duration:  duration,
		})
		outcome.result = result
		if !shouldRetryExecution(result) || execution == request.RetryPolicy.Execution.MaximumAttempts {
			break
		}
		if request.RetryPolicy.Execution.Interval > 0 {
			delay := request.RetryPolicy.Execution.Interval
			if groupTimeout := request.RetryPolicy.Execution.GroupTimeout; groupTimeout > 0 {
				remaining := groupTimeout - workflow.Now(ctx).Sub(groupStarted)
				if remaining <= 0 {
					break
				}
				if remaining < delay {
					delay = remaining
				}
			}
			if err := workflow.Sleep(ctx, delay); err != nil {
				return groupOutcome{}, fmt.Errorf("waiting to retry container execution: %w", err)
			}
			if delay < request.RetryPolicy.Execution.Interval {
				break
			}
		}
	}
	return outcome, nil
}
