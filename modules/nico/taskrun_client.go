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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

type createTaskRunRequest struct {
	SiteID      string            `json:"siteId"`
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Options     taskRunOptions    `json:"options"`
	Operation   *TaskRunOperation `json:"operation"`
	Selector    *taskRunSelector  `json:"selector,omitempty"`
}

// taskRunRefRequest is the body every lifecycle transition takes. Reason is
// only meaningful on cancel, and ExpectedPhaseIndex only on advance; both stay
// absent otherwise.
//
// ExpectedPhaseIndex is a pointer because phase indices are zero-based, so an
// omitempty int would silently drop a guard on phase 0.
type taskRunRefRequest struct {
	SiteID             string `json:"siteId"`
	Reason             string `json:"reason,omitempty"`
	ExpectedPhaseIndex *int   `json:"expectedPhaseIndex,omitempty"`
}

// ListTaskRuns fetches one page of task runs via GET /v2/org/<org>/nico/task/run.
func (c *client) ListTaskRuns(ctx context.Context, args ListTaskRunsArgs) ([]*TaskRun, error) {
	const operation = "list_task_runs"
	// NICo's list filter omits Unknown, so a script filtering on it would get a
	// 400 rather than an empty page.
	if args.Status != "" {
		if !isKnownTaskRunStatus(args.Status) || args.Status == TaskRunStatusUnknown {
			return nil, &definitiveResponseError{msg: fmt.Sprintf(
				"%s: cannot filter on status %q", operation, args.Status)}
		}
	}
	if args.OperationType != "" &&
		args.OperationType != OperationTypeFirmwareControl && args.OperationType != OperationTypePowerControl {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: unknown operation type %q; want %s or %s", operation, args.OperationType,
			OperationTypeFirmwareControl, OperationTypePowerControl)}
	}

	query := url.Values{"siteId": {args.SiteID}}
	if args.Status != "" {
		query.Set("status", args.Status)
	}
	if args.OperationType != "" {
		query.Set("operationType", args.OperationType)
	}
	setPagination(query, args.PageNumber, args.PageSize)

	var runs []*TaskRun
	if err := c.doJSON(ctx, "GET", "nico/task/run", query, nil, &runs, http.StatusOK); err != nil {
		return nil, err
	}
	return runs, nil
}

// GetTaskRun fetches one task run via GET /v2/org/<org>/nico/task/run/<id>.
func (c *client) GetTaskRun(ctx context.Context, runID, siteID string, includeStats bool) (*TaskRun, error) {
	const operation = "get_task_run"
	if runID == "" {
		return nil, &definitiveResponseError{msg: operation + ": task run id is required"}
	}
	query := url.Values{"siteId": {siteID}}
	if includeStats {
		query.Set("includeStats", "true")
	}

	var run TaskRun
	if err := c.doJSON(ctx, "GET", "nico/task/run/"+url.PathEscape(runID),
		query, nil, &run, http.StatusOK); err != nil {
		return nil, err
	}
	if err := validateTaskRunResponse(operation, &run, runID); err != nil {
		return nil, err
	}
	return &run, nil
}

// CreateTaskRun submits a new campaign. NICo returns the created run in
// Pending; nothing executes until it starts.
func (c *client) CreateTaskRun(ctx context.Context, args CreateTaskRunArgs) (*TaskRun, error) {
	const operation = "create_task_run"
	body, err := buildCreateTaskRunRequest(operation, args)
	if err != nil {
		return nil, err
	}
	return c.submitTaskRunRequest(ctx, operation, http.MethodPost, "nico/task/run", body, http.StatusCreated)
}

// PauseTaskRun stops new targets being claimed. In-flight targets run to
// completion, so the returned run is the last known state rather than a
// settled one.
func (c *client) PauseTaskRun(ctx context.Context, args TaskRunRefArgs) (*TaskRun, error) {
	return c.taskRunTransition(ctx, "pause_task_run", args, "pause")
}

// ResumeTaskRun clears an operator pause only. A run held at a phase gate needs
// AdvanceTaskRun instead.
func (c *client) ResumeTaskRun(ctx context.Context, args TaskRunRefArgs) (*TaskRun, error) {
	return c.taskRunTransition(ctx, "resume_task_run", args, "resume")
}

// AdvanceTaskRun releases a run held at a phase gate into its next phase.
//
// ExpectedPhaseIndex, when set, is an optimistic guard: NICo rejects the
// advance if the phase that would open is not the one the caller expected,
// which stops a stale script opening the wrong phase of a rollout.
func (c *client) AdvanceTaskRun(ctx context.Context, args TaskRunRefArgs) (*TaskRun, error) {
	if args.ExpectedPhaseIndex != nil && *args.ExpectedPhaseIndex < 0 {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"advance_task_run: expected_phase_index must not be negative, got %d", *args.ExpectedPhaseIndex)}
	}
	return c.taskRunTransition(ctx, "advance_task_run", args, "advance")
}

// CancelTaskRun is best effort: it cascades to the current phase's in-flight
// tasks and leaves unclaimed targets unstarted.
func (c *client) CancelTaskRun(ctx context.Context, args TaskRunRefArgs) (*TaskRun, error) {
	return c.taskRunTransition(ctx, "cancel_task_run", args, "cancel")
}

func (c *client) taskRunTransition(ctx context.Context, operation string, args TaskRunRefArgs, verb string) (*TaskRun, error) {
	if args.RunID == "" {
		return nil, &definitiveResponseError{msg: operation + ": task run id is required"}
	}
	run, err := c.submitTaskRunRequest(ctx, operation, http.MethodPost,
		"nico/task/run/"+url.PathEscape(args.RunID)+"/"+verb,
		taskRunRefRequest{
			SiteID: args.SiteID, Reason: args.Reason, ExpectedPhaseIndex: args.ExpectedPhaseIndex,
		}, http.StatusAccepted)
	if err != nil {
		return nil, err
	}
	if err := validateTaskRunResponse(operation, run, args.RunID); err != nil {
		return nil, err
	}
	return run, nil
}

// buildCreateTaskRunRequest assembles the nested request body and enforces the
// constraints NICo documents, so an invalid campaign fails before submission
// rather than after a partial round trip.
func buildCreateTaskRunRequest(operation string, args CreateTaskRunArgs) (*createTaskRunRequest, error) {
	if args.Name == "" {
		return nil, &definitiveResponseError{msg: operation + ": name is required"}
	}
	if err := validateTaskRunOperation(args.Operation); err != nil {
		return nil, &definitiveResponseError{msg: operation + ": " + err.Error()}
	}
	if args.MaxConcurrentTargets <= 0 {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: max_concurrent_targets must be positive, got %d", operation, args.MaxConcurrentTargets)}
	}
	if err := validatePhasePolicy(args.PhasePolicy); err != nil {
		return nil, &definitiveResponseError{msg: operation + ": " + err.Error()}
	}
	if err := validateSafetyGates(args.SafetyGates); err != nil {
		return nil, &definitiveResponseError{msg: operation + ": " + err.Error()}
	}
	for _, gate := range args.SafetyGates {
		scope := ""
		if gate.FailureRate != nil {
			scope = gate.FailureRate.Scope
		} else {
			scope = gate.FailureCount.Scope
		}
		if scope != "" && !isValidGateScope(scope) {
			return nil, &definitiveResponseError{msg: fmt.Sprintf(
				"%s: unknown gate scope %q; want %s or %s", operation, scope,
				GateScopeCurrentPhase, GateScopeCumulativeRun)}
		}
	}
	retry, err := buildConflictRetry(operation, args)
	if err != nil {
		return nil, err
	}
	if args.SelectorPercent < 0 || args.SelectorPercent > 100 {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: selector_percent must be between 0 and 100, got %d", operation, args.SelectorPercent)}
	}

	body := &createTaskRunRequest{
		SiteID:      args.SiteID,
		Name:        args.Name,
		Description: args.Description,
		Operation:   args.Operation,
		Options: taskRunOptions{
			MaxConcurrentTargets: args.MaxConcurrentTargets,
			PhasePolicy:          args.PhasePolicy,
		},
	}
	if len(args.ExcludeRunIDs) > 0 {
		// NICo nests this under operation, so copy rather than mutate the
		// caller's operation value.
		op := *args.Operation
		op.ExcludeRunIDs = args.ExcludeRunIDs
		body.Operation = &op
	}
	if len(args.SafetyGates) > 0 {
		body.Options.SafetyPolicy = &safetyPolicy{Gates: args.SafetyGates}
	}
	if retry != nil {
		body.Options.ConflictPolicy = &conflictPolicy{Retry: retry}
	}
	if args.OrderingSeed != "" {
		body.Options.OrderingPolicy = &orderingPolicy{Random: &randomOrdering{Seed: args.OrderingSeed}}
	}
	// Zero means the caller said nothing, which NICo reads as the full scope.
	if args.SelectorPercent > 0 && args.SelectorPercent < 100 {
		body.Selector = &taskRunSelector{
			Percentage: &percentageSelector{Percent: args.SelectorPercent, Seed: args.SelectorSeed},
		}
	}
	return body, nil
}

func buildConflictRetry(operation string, args CreateTaskRunArgs) (*conflictRetry, error) {
	for name, value := range map[string]string{
		"retry_timeout":       args.RetryTimeout,
		"initial_retry_delay": args.InitialRetryDelay,
		"max_retry_delay":     args.MaxRetryDelay,
	} {
		if value == "" {
			continue
		}
		parsed, err := time.ParseDuration(value)
		if err != nil || parsed <= 0 {
			return nil, &definitiveResponseError{msg: fmt.Sprintf(
				"%s: %s must be a positive duration, got %q", operation, name, value)}
		}
	}
	if args.RetryTimeout == "" && args.InitialRetryDelay == "" && args.MaxRetryDelay == "" {
		return nil, nil
	}
	return &conflictRetry{
		RetryTimeout:      args.RetryTimeout,
		InitialRetryDelay: args.InitialRetryDelay,
		MaxRetryDelay:     args.MaxRetryDelay,
	}, nil
}

func validateTaskRunResponse(operation string, run *TaskRun, wantID string) error {
	if run.ID != wantID {
		return &definitiveResponseError{msg: fmt.Sprintf(
			"%s: response id %q does not match requested task run %q", operation, run.ID, wantID)}
	}
	if !isKnownTaskRunStatus(run.Status) {
		return &definitiveResponseError{msg: fmt.Sprintf(
			"%s: response has unknown status %q for task run %q", operation, run.Status, run.ID)}
	}
	return nil
}

// submitTaskRunRequest performs a run-mutating POST. Like submitTaskRequest it
// avoids doJSON so the response status survives: an ambiguous failure may have
// already created or transitioned a run, and the activity layer decides what is
// safe to retry.
func (c *client) submitTaskRunRequest(
	ctx context.Context, operation, method, apiPath string, requestBody any, expectedStatus int,
) (*TaskRun, error) {
	if relay := c.agentRelay(); relay != nil {
		response, err := relay.relay(ctx, method, c.scopedAPIPath(apiPath), nil, requestBody)
		if err != nil {
			// Not a notSubmittedError: NICo may have received this.
			return nil, err
		}
		return decodeTaskRunMutationResponse(operation, response.StatusCode, response.BodyJSON, expectedStatus)
	}

	tok, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, &notSubmittedError{err: fmt.Errorf("auth: %w", err)}
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return nil, &definitiveResponseError{msg: fmt.Sprintf("%s: encode request: %v", operation, err)}
	}

	req, err := http.NewRequestWithContext(ctx, method, c.apiURL(apiPath, nil), bytes.NewReader(body))
	if err != nil {
		return nil, &definitiveResponseError{msg: fmt.Sprintf("%s: build request: %v", operation, err)}
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Not a notSubmittedError: NICo may have received this.
		return nil, fmt.Errorf("%s: do request: %w", operation, err)
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		if resp.StatusCode != expectedStatus {
			return nil, &httpResponseError{
				operation:  operation,
				statusCode: resp.StatusCode,
				body:       fmt.Sprintf("%s (body read error: %v)", truncate(respBody, 512), readErr),
			}
		}
		return nil, &acceptedResponseError{msg: fmt.Sprintf(
			"%s: read HTTP %d response: %v", operation, expectedStatus, readErr)}
	}
	return decodeTaskRunMutationResponse(operation, resp.StatusCode, respBody, expectedStatus)
}

func decodeTaskRunMutationResponse(operation string, statusCode int, body []byte, expectedStatus int) (*TaskRun, error) {
	if statusCode != expectedStatus {
		return nil, &httpResponseError{
			operation: operation, statusCode: statusCode, body: truncate(body, 512),
		}
	}

	var run TaskRun
	if err := json.Unmarshal(body, &run); err != nil {
		return nil, &acceptedResponseError{msg: fmt.Sprintf(
			"%s: decode HTTP %d response: %v", operation, expectedStatus, err)}
	}
	if run.ID == "" {
		return nil, &acceptedResponseError{msg: operation + ": NICo returned a task run with no id"}
	}
	return &run, nil
}
