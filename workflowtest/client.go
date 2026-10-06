// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const workflowPollInterval = 100 * time.Millisecond

// Workflow identifies the single production HTTP submission made by StartWorkflow.
type Workflow struct {
	ID string
}

// WorkflowObservation is the production query API response for a terminal run.
type WorkflowObservation struct {
	WorkflowID  string          `json:"workflow_id"`
	QueryResult json.RawMessage `json:"queryResult"`
	Status      string          `json:"status"`
}

type workflowStatus struct {
	WorkflowID string `json:"workflow_id"`
	Status     string `json:"status"`
}

// StartWorkflow submits exactly one request through Remediation Orchestrator's production API.
// It never replays an ambiguous submission.
func (environment *Environment) StartWorkflow(ctx context.Context, script, function string, arguments any) (Workflow, error) {
	body, err := json.Marshal(arguments)
	if err != nil {
		return Workflow{}, fmt.Errorf("marshal workflow arguments: %w", err)
	}
	endpoint, err := url.JoinPath(environment.BaseURL, "api/v1/script", script, function)
	if err != nil {
		return Workflow{}, fmt.Errorf("construct workflow start URL: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Workflow{}, fmt.Errorf("create workflow start request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")

	response, err := environment.httpClient.Do(request)
	if err != nil {
		return Workflow{}, fmt.Errorf("submit workflow once; acceptance is unknown and the request was not replayed: %w", err)
	}
	responseBody, readErr := readResponse(response)
	if readErr != nil {
		return Workflow{}, fmt.Errorf("read workflow start response after HTTP %d: %w", response.StatusCode, readErr)
	}
	if response.StatusCode != http.StatusAccepted {
		return Workflow{}, unexpectedStatus("start workflow", response.StatusCode, responseBody)
	}
	var result struct {
		WorkflowID string `json:"workflow_id"`
	}
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return Workflow{}, fmt.Errorf("decode HTTP 202 workflow response %q: %w", strings.TrimSpace(string(responseBody)), err)
	}
	if result.WorkflowID == "" {
		return Workflow{}, fmt.Errorf("HTTP 202 workflow response has an empty workflow_id: %s", strings.TrimSpace(string(responseBody)))
	}
	return Workflow{ID: result.WorkflowID}, nil
}

// AwaitWorkflow polls the production status API until the workflow reaches a
// terminal state or ctx expires, then queries the result of a completed run.
func (environment *Environment) AwaitWorkflow(ctx context.Context, script, function string, workflow Workflow) (WorkflowObservation, error) {
	statusEndpoint, err := workflowEndpoint(environment.BaseURL, workflow.ID, "api/v1/script", script, "workflow/status")
	if err != nil {
		return WorkflowObservation{}, fmt.Errorf("construct workflow status URL: %w", err)
	}
	queryEndpoint, err := workflowEndpoint(environment.BaseURL, workflow.ID, "api/v1/script", script, function, "workflow/query")
	if err != nil {
		return WorkflowObservation{}, fmt.Errorf("construct workflow query URL: %w", err)
	}

	ticker := time.NewTicker(workflowPollInterval)
	defer ticker.Stop()
	var lastDetail string
	for {
		status, statusCode, body, statusErr := environment.queryWorkflowStatus(ctx, statusEndpoint)
		if statusErr != nil {
			return WorkflowObservation{}, statusErr
		}
		if statusCode == http.StatusOK {
			lastDetail = strings.TrimSpace(string(body))
			switch status.Status {
			case "WORKFLOW_EXECUTION_STATUS_RUNNING":
			case "WORKFLOW_EXECUTION_STATUS_COMPLETED":
				observation, queryStatusCode, queryBody, queryErr := environment.queryWorkflow(ctx, queryEndpoint)
				if queryErr != nil {
					return WorkflowObservation{}, queryErr
				}
				if queryStatusCode != http.StatusOK {
					return WorkflowObservation{}, unexpectedStatus("query completed workflow", queryStatusCode, queryBody)
				}
				return observation, nil
			default:
				return WorkflowObservation{}, fmt.Errorf("workflow %s reached terminal status %s: %s", workflow.ID, status.Status, lastDetail)
			}
		} else {
			lastDetail = fmt.Sprintf("HTTP %d: %s", statusCode, strings.TrimSpace(string(body)))
			if statusCode != http.StatusInternalServerError {
				return WorkflowObservation{}, unexpectedStatus("query workflow status", statusCode, body)
			}
		}

		select {
		case <-ctx.Done():
			return WorkflowObservation{}, fmt.Errorf("query workflow %s before deadline: %w; last response: %s", workflow.ID, ctx.Err(), lastDetail)
		case <-environment.processDone:
			return WorkflowObservation{}, fmt.Errorf("production Maestro child exited while querying workflow %s: %v; last response: %s", workflow.ID, environment.getProcessError(), lastDetail)
		case <-ticker.C:
		}
	}
}

func workflowEndpoint(baseURL, workflowID string, pathElements ...string) (string, error) {
	endpoint, err := url.JoinPath(baseURL, pathElements...)
	if err != nil {
		return "", err
	}
	parsedEndpoint, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	query := parsedEndpoint.Query()
	query.Set("workflow_id", workflowID)
	parsedEndpoint.RawQuery = query.Encode()
	return parsedEndpoint.String(), nil
}

func (environment *Environment) queryWorkflowStatus(ctx context.Context, endpoint string) (workflowStatus, int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return workflowStatus{}, 0, nil, fmt.Errorf("create workflow status request: %w", err)
	}
	response, err := environment.httpClient.Do(request)
	if err != nil {
		return workflowStatus{}, 0, nil, fmt.Errorf("send workflow status request: %w", err)
	}
	body, err := readResponse(response)
	if err != nil {
		return workflowStatus{}, response.StatusCode, nil, fmt.Errorf("read workflow status HTTP %d response: %w", response.StatusCode, err)
	}
	if response.StatusCode != http.StatusOK {
		return workflowStatus{}, response.StatusCode, body, nil
	}
	var status workflowStatus
	if err := json.Unmarshal(body, &status); err != nil {
		return workflowStatus{}, response.StatusCode, body, fmt.Errorf("decode workflow status response %q: %w", strings.TrimSpace(string(body)), err)
	}
	return status, response.StatusCode, body, nil
}

func (environment *Environment) queryWorkflow(ctx context.Context, endpoint string) (WorkflowObservation, int, []byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return WorkflowObservation{}, 0, nil, fmt.Errorf("create workflow query request: %w", err)
	}
	response, err := environment.httpClient.Do(request)
	if err != nil {
		return WorkflowObservation{}, 0, nil, fmt.Errorf("send workflow query request: %w", err)
	}
	body, err := readResponse(response)
	if err != nil {
		return WorkflowObservation{}, response.StatusCode, nil, fmt.Errorf("read workflow query HTTP %d response: %w", response.StatusCode, err)
	}
	if response.StatusCode != http.StatusOK {
		return WorkflowObservation{}, response.StatusCode, body, nil
	}
	var observation WorkflowObservation
	if err := json.Unmarshal(body, &observation); err != nil {
		return WorkflowObservation{}, response.StatusCode, body, fmt.Errorf("decode workflow query response %q: %w", strings.TrimSpace(string(body)), err)
	}
	return observation, response.StatusCode, body, nil
}

func readResponse(response *http.Response) ([]byte, error) {
	defer response.Body.Close()
	return io.ReadAll(io.LimitReader(response.Body, 1<<20))
}

func unexpectedStatus(operation string, statusCode int, body []byte) error {
	return fmt.Errorf("%s returned HTTP %d: %s", operation, statusCode, strings.TrimSpace(string(body)))
}
