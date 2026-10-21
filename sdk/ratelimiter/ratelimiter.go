// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ratelimiter

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// GetWorkflowName derives the workflow name from an identifier (e.g., "slurm" -> "slurm_rate_limiter")
func GetWorkflowName(identifier string) string {
	return identifier + "_rate_limiter"
}

// GetMetricNames derives all metric names from an identifier
func GetMetricNames(identifier string) (queueLength, unexpectedEmptyQueue, delay string) {
	return fmt.Sprintf("maestro_%s_rate_limiter_queue_length", identifier),
		fmt.Sprintf("maestro_%s_rate_limiter_unexpected_empty_queue", identifier),
		fmt.Sprintf("%s_rate_limiter_delay", identifier)
}

const (
	waitForRateLimitSignalName     = "wait-for-rate-limit"
	callPermittedSignalName        = "call-permitted-by-rate-limiter"
	updateRateLimitSignalName      = "update-rate-limit"
	requestScopedPermissionVersion = "rate-limiter-request-scoped-permission"
)

type waitForRateLimitSignal struct {
	CallbackWorkflowID string
	CallbackRunID      string
	RequestID          string
	CallbackSignalName string `json:",omitempty"`
}

type updateRateLimitSignal struct {
	NewRateLimit float64
}

type rateLimitRequest struct {
	CallbackWorkflowID string
	CallbackRunID      string
	RequestID          string
	ToRunAt            time.Time
	CallbackSignalName string `json:",omitempty"`
}

type rateLimiterWorkflowArgs struct {
	InProgressRequests         []rateLimitRequest
	LastRequestExecutedAt      time.Time
	RateLimit                  float64
	MetricQueueLength          string
	MetricUnexpectedEmptyQueue string
	MetricDelay                string
}

// RateLimiterWorkflow is a long-running workflow that manages rate limiting for operations
func RateLimiterWorkflow(ctx workflow.Context, args rateLimiterWorkflowArgs) error {
	// this is a queue, requests get pushed to the end and popped from the front. this keeps
	// the slice in sorted order based on the ToRunAt field.
	rateLimitRequests := args.InProgressRequests
	lastRequestExecutedAt := args.LastRequestExecutedAt
	rateLimit := args.RateLimit
	metricQueueLength := args.MetricQueueLength
	metricUnexpectedEmptyQueue := args.MetricUnexpectedEmptyQueue
	metricDelay := args.MetricDelay

	// Backfill metric names for workflows started before the refactor that added these fields
	// to the args, or for workflows started manually without them.
	if metricQueueLength == "" || metricUnexpectedEmptyQueue == "" || metricDelay == "" {
		identifier := strings.TrimSuffix(workflow.GetInfo(ctx).WorkflowExecution.ID, "_rate_limiter")
		metricQueueLength, metricUnexpectedEmptyQueue, metricDelay = GetMetricNames(identifier)
	}

	waitForRateLimitCh := workflow.GetSignalChannel(ctx, waitForRateLimitSignalName)
	updateRateLimitCh := workflow.GetSignalChannel(ctx, updateRateLimitSignalName)
	shouldContinueAsNewCh := workflow.NewChannel(ctx)

	// When dealing with workflows that are very long-running, we need to be careful to avoid
	// the situation of the workflow history getting too large, as Temporal will terminate
	// workflows once certain limits are hit. This goroutine waits until the Temporal suggests
	// that the workflow should be continue-as-new'd, and then sends a message on a channel.
	// When we receive that message, we continue-as-new the workflow, passing in all the
	// information needed to restart the workflow with all the information needed to get back
	// to the state of the workflow.
	workflow.Go(ctx, func(ctx workflow.Context) {
		err := workflow.Await(ctx, func() bool {
			return workflow.GetInfo(ctx).GetContinueAsNewSuggested()
		})
		// err is returned in the case of a cancel, in this case, just stop this goroutine
		if err != nil {
			return
		}
		shouldContinueAsNewCh.Send(ctx, struct{}{})
	})

	for {
		workflow.GetMetricsHandler(ctx).Gauge(metricQueueLength).Update(float64(len(rateLimitRequests)))

		now := workflow.Now(ctx)

		selector := workflow.NewSelector(ctx)

		shouldContinueAsNew := false
		selector.AddReceive(shouldContinueAsNewCh, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, nil)
			shouldContinueAsNew = true
		})

		var rateLimitSignalMessage waitForRateLimitSignal
		rateLimitSignalReceived := false
		selector.AddReceive(waitForRateLimitCh, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, &rateLimitSignalMessage)
			rateLimitSignalReceived = true
		})

		var updateRateMessage updateRateLimitSignal
		rateLimitUpdateReceived := false
		selector.AddReceive(updateRateLimitCh, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, &updateRateMessage)
			rateLimitUpdateReceived = true
		})

		shouldAllowRequest := false
		if len(rateLimitRequests) > 0 {
			firstToRunAt := rateLimitRequests[0].ToRunAt
			selector.AddFuture(workflow.NewTimer(ctx, firstToRunAt.Sub(now)), func(f workflow.Future) {
				shouldAllowRequest = true
			})
		}

		var ctxErr error
		selector.AddReceive(ctx.Done(), func(c workflow.ReceiveChannel, more bool) {
			ctxErr = ctx.Err()
		})

		selector.Select(ctx)

		if shouldContinueAsNew {
			// Before restarting the workflow with a continue-as-new, it is good practice to
			// drain all the signal channels, since after a continue-as-new, the unprocessed
			// signals would be lost.
			//
			// See https://temporal.io/blog/very-long-running-workflows#continue-as-new for
			// more information.
			for {
				var signalMessage waitForRateLimitSignal
				if ok := waitForRateLimitCh.ReceiveAsync(&signalMessage); !ok {
					break
				}
				rateLimitRequests = append(rateLimitRequests, rateLimitRequest{
					CallbackWorkflowID: signalMessage.CallbackWorkflowID,
					CallbackRunID:      signalMessage.CallbackRunID,
					RequestID:          signalMessage.RequestID,
					CallbackSignalName: signalMessage.CallbackSignalName,
					ToRunAt:            getNextTime(now, rateLimitRequests, lastRequestExecutedAt, rateLimit),
				})
			}
			for {
				var signalMessage updateRateLimitSignal
				if ok := updateRateLimitCh.ReceiveAsync(&signalMessage); !ok {
					break
				}
				rateLimit = signalMessage.NewRateLimit
			}
			return workflow.NewContinueAsNewError(ctx, RateLimiterWorkflow, rateLimiterWorkflowArgs{
				InProgressRequests:         rateLimitRequests,
				LastRequestExecutedAt:      lastRequestExecutedAt,
				RateLimit:                  rateLimit,
				MetricQueueLength:          metricQueueLength,
				MetricUnexpectedEmptyQueue: metricUnexpectedEmptyQueue,
				MetricDelay:                metricDelay,
			})
		}

		if ctxErr != nil {
			return ctxErr
		}

		if rateLimitSignalReceived {
			rateLimitRequests = append(rateLimitRequests, rateLimitRequest{
				CallbackWorkflowID: rateLimitSignalMessage.CallbackWorkflowID,
				CallbackRunID:      rateLimitSignalMessage.CallbackRunID,
				RequestID:          rateLimitSignalMessage.RequestID,
				CallbackSignalName: rateLimitSignalMessage.CallbackSignalName,
				ToRunAt:            getNextTime(now, rateLimitRequests, lastRequestExecutedAt, rateLimit),
			})
		}

		if rateLimitUpdateReceived {
			rateLimit = updateRateMessage.NewRateLimit
			// Note: Existing queued requests keep their scheduled times.
			// Only new requests will use the updated rate limit.
		}

		if shouldAllowRequest {
			if len(rateLimitRequests) == 0 {
				workflow.GetMetricsHandler(ctx).Counter(metricUnexpectedEmptyQueue).Inc(1)
				workflow.GetLogger(ctx).Warn(
					"was supposed to allow a rate-limited request through, but the queue of rate-limited requests was empty",
				)
				continue
			}
			poppedRequest := rateLimitRequests[0]
			rateLimitRequests = rateLimitRequests[1:]
			lastRequestExecutedAt = now

			// This is done in a goroutine since we want to quickly loop back into our for-select loop,
			// and the code done in the goroutine is best-effort
			workflow.Go(ctx, func(ctx workflow.Context) {
				signalName := poppedRequest.CallbackSignalName
				if signalName == "" {
					// Recorded requests predate request-specific callback channels.
					signalName = callPermittedSignalName
				}
				fut := workflow.SignalExternalWorkflow(
					ctx,
					poppedRequest.CallbackWorkflowID,
					poppedRequest.CallbackRunID,
					signalName,
					poppedRequest.RequestID,
				)
				signalErr := fut.Get(ctx, nil)
				if signalErr != nil {
					workflow.GetLogger(ctx).Error(
						"failed to send call-permitted-by-rate-limiter signal back to workflow",
						"workflow_id", poppedRequest.CallbackWorkflowID,
						"run_id", poppedRequest.CallbackRunID,
					)
				}
			})
		}
	}
}

func getNextTime(now time.Time, rateLimitRequests []rateLimitRequest, lastRequestExecutedAt time.Time, rateLimit float64) time.Time {
	// If rate limit is 0, execute immediately (no rate limiting)
	if rateLimit == 0 {
		return now
	}

	timeBetweenRequests := time.Duration(float64(time.Second) / rateLimit)

	// we want to ensure that the next request is sufficiently after the last request that was executed
	nextTime := timeMax(now, lastRequestExecutedAt.Add(timeBetweenRequests))

	// we want to ensure that if there are more requests scheduled, we schedule this next time after the
	// last currently-scheduled request
	if len(rateLimitRequests) > 0 {
		lastToRunAt := rateLimitRequests[len(rateLimitRequests)-1].ToRunAt
		nextTime = timeMax(nextTime, lastToRunAt.Add(timeBetweenRequests))
	}

	return nextTime
}

func timeMax(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// WaitForPermissionOptions separates the rate-limiter identity from the Temporal workflow instance.
type WaitForPermissionOptions struct {
	Identifier string
	WorkflowID string
}

// WaitForPermission is called before executing a rate-limited operation.
// It waits for permission from the rate limiter workflow before allowing the operation to proceed.
// If the rate limiter is unavailable or times out, the operation proceeds anyway with a warning.
func WaitForPermission(ctx workflow.Context, opts WaitForPermissionOptions) {
	_ = waitForPermission(ctx, opts, false)
}

// RequirePermission returns an error instead of allowing a request without a grant.
func RequirePermission(ctx workflow.Context, opts WaitForPermissionOptions) error {
	return waitForPermission(ctx, opts, true)
}

func waitForPermission(ctx workflow.Context, opts WaitForPermissionOptions, required bool) error {
	logger := workflow.GetLogger(ctx)
	info := workflow.GetInfo(ctx)
	_, _, metricDelay := GetMetricNames(opts.Identifier)

	startedAt := workflow.Now(ctx)
	defer func() {
		workflow.GetMetricsHandler(ctx).Timer(metricDelay).Record(time.Since(startedAt))
	}()

	// Generate a deterministic random request ID using side effect
	var requestID string
	sideEffectResult := workflow.SideEffect(ctx, func(ctx workflow.Context) any {
		return uuid.New().String()
	})
	if err := sideEffectResult.Get(&requestID); err != nil {
		if required {
			return fmt.Errorf("generate rate-limit request ID: %w", err)
		}
		logger.Warn(
			"Failed to generate request ID, proceeding without rate limiting",
			"error", err,
		)
		return nil
	}

	// Preserve the callback channel expected by already recorded requests.
	callbackSignalName := ""
	signalName := callPermittedSignalName
	if workflow.GetVersion(ctx, requestScopedPermissionVersion, workflow.DefaultVersion, 1) != workflow.DefaultVersion {
		callbackSignalName = callPermittedSignalName + "/" + requestID
		signalName = callbackSignalName
	}
	callPermittedCh := workflow.GetSignalChannel(ctx, signalName)

	signalErr := workflow.SignalExternalWorkflow(
		ctx,
		opts.WorkflowID,
		"", // empty run ID means signal the latest run
		waitForRateLimitSignalName,
		waitForRateLimitSignal{
			CallbackWorkflowID: info.WorkflowExecution.ID,
			CallbackRunID:      info.WorkflowExecution.RunID,
			RequestID:          requestID,
			CallbackSignalName: callbackSignalName,
		},
	).Get(ctx, nil)

	if signalErr != nil {
		if required {
			return fmt.Errorf("request rate-limit permission: %w", signalErr)
		}
		logger.Warn(
			"Failed to signal rate limiter, proceeding without rate limiting",
			"error", signalErr,
			"rate_limiter_workflow_id", opts.WorkflowID,
			"request_id", requestID,
		)
		return nil
	}

	// Wait for permission signal with 10 minute timeout
	timeoutTimer := workflow.NewTimer(ctx, 10*time.Minute)

	for {
		if required && ctx.Err() != nil {
			return ctx.Err()
		}
		selector := workflow.NewSelector(ctx)

		var receivedRequestID string
		selector.AddReceive(callPermittedCh, func(c workflow.ReceiveChannel, more bool) {
			c.Receive(ctx, &receivedRequestID)
		})

		timedOut := false
		selector.AddFuture(timeoutTimer, func(f workflow.Future) {
			timedOut = true
		})

		selector.Select(ctx)

		if timedOut {
			if required {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return fmt.Errorf("rate-limit permission timed out after 10 minutes")
			}
			logger.Warn(
				"Rate limiter permission timeout after 10 minutes, proceeding without rate limiting",
				"rate_limiter_workflow_id", opts.WorkflowID,
				"request_id", requestID,
			)
			return nil
		}

		if receivedRequestID != "" {
			// Check if this signal is for us
			if receivedRequestID == requestID {
				// This is our signal, we can proceed
				logger.Debug(
					"Rate limiter permission granted",
					"rate_limiter_workflow_id", opts.WorkflowID,
					"request_id", requestID,
				)
				return nil
			}

			// Not our signal, continue waiting for the next one
			continue
		}

		// Shouldn't reach here, but handle it gracefully
		if required {
			return fmt.Errorf("rate-limit wait ended without permission")
		}
		logger.Warn(
			"Unexpected state: selector returned without permission or timeout, proceeding without rate limiting",
			"rate_limiter_workflow_id", opts.WorkflowID,
			"request_id", requestID,
		)
		return nil
	}
}

// PersistentWorkflowSpec returns the persistent workflow spec for a rate limiter.
func PersistentWorkflowSpec(identifier string, rateLimit float64) temporalutil.PersistentWorkflowSpec {
	workflowName := GetWorkflowName(identifier)
	metricQueueLength, metricUnexpectedEmptyQueue, metricDelay := GetMetricNames(identifier)

	return temporalutil.PersistentWorkflowSpec{
		WorkflowID:   workflowName,
		WorkflowName: workflowName,
		Workflow:     RateLimiterWorkflow,
		StartArgs: []any{rateLimiterWorkflowArgs{
			RateLimit:                  rateLimit,
			MetricQueueLength:          metricQueueLength,
			MetricUnexpectedEmptyQueue: metricUnexpectedEmptyQueue,
			MetricDelay:                metricDelay,
		}},
		AlreadyStartedSignal: &temporalutil.PersistentWorkflowSignal{
			Name: updateRateLimitSignalName,
			Arg: updateRateLimitSignal{
				NewRateLimit: rateLimit,
			},
		},
	}
}
