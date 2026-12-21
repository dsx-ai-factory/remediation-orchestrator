// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	statusPrefix     = "WORKFLOW_EXECUTION_STATUS_"
	statusRunning    = "RUNNING"
	statusCompleted  = "COMPLETED"
	pollInterval     = 2 * time.Second
	maxResponseBytes = 4 << 20
)

// flow names one read flow: the program file and the function the script API starts.
type flow struct {
	name     string
	script   string
	function string
}

var (
	lookupFlow = flow{name: "node_lookup", script: "node_lookup.star", function: "node_lookup"}
	watchFlow  = flow{name: "node_watch", script: "node_watch.star", function: "node_watch"}
)

func flowByName(name string) (flow, error) {
	switch name {
	case lookupFlow.name:
		return lookupFlow, nil
	case watchFlow.name:
		return watchFlow, nil
	}
	return flow{}, fmt.Errorf("unknown flow %q: use %q or %q", name, lookupFlow.name, watchFlow.name)
}

// flowsClient calls the orchestrator's script API as one caller.
type flowsClient struct {
	base   *url.URL
	token  string
	tenant string
	http   *http.Client
	poll   time.Duration
}

func newFlowsClient(baseURL, token, tenant string, httpClient *http.Client) (*flowsClient, error) {
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, fmt.Errorf("the orchestrator's base URL %q is not an http or https URL", baseURL)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	return &flowsClient{base: base, token: token, tenant: tenant, http: httpClient, poll: pollInterval}, nil
}

func (c *flowsClient) do(ctx context.Context, method string, pathSegments []string, query url.Values, body any) ([]byte, error) {
	target := c.base.JoinPath(pathSegments...)
	if c.tenant != "" {
		if query == nil {
			query = url.Values{}
		}
		query.Set("tenant", c.tenant)
	}
	target.RawQuery = query.Encode()
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), payload)
	if err != nil {
		return nil, err
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("the orchestrator answered %d: %s", response.StatusCode, strings.TrimSpace(string(content[:min(len(content), 500)])))
	}
	return content, nil
}

// start starts a flow and returns the id of its run.
func (c *flowsClient) start(ctx context.Context, f flow, arguments map[string]any) (string, error) {
	content, err := c.do(ctx, http.MethodPost, []string{"api", "v1", "script", f.script, f.function}, nil, arguments)
	if err != nil {
		return "", err
	}
	var started struct {
		WorkflowID string `json:"workflow_id"`
	}
	if err = json.Unmarshal(content, &started); err != nil || started.WorkflowID == "" {
		return "", errors.New("the orchestrator's answer to the start names no run")
	}
	return started.WorkflowID, nil
}

// status returns the run's state without the Temporal prefix: RUNNING, COMPLETED, FAILED, ...
func (c *flowsClient) status(ctx context.Context, f flow, runID string) (string, error) {
	content, err := c.do(ctx, http.MethodGet, []string{"api", "v1", "script", f.script, "workflow", "status"}, url.Values{"workflow_id": {runID}}, nil)
	if err != nil {
		return "", err
	}
	var state struct {
		Status string `json:"status"`
	}
	if err = json.Unmarshal(content, &state); err != nil || state.Status == "" {
		return "", errors.New("the orchestrator's answer names no state for the run")
	}
	return strings.TrimPrefix(state.Status, statusPrefix), nil
}

// result returns what a finished run returned.
func (c *flowsClient) result(ctx context.Context, f flow, runID string) (json.RawMessage, error) {
	content, err := c.do(ctx, http.MethodGet, []string{"api", "v1", "script", f.script, f.function, "workflow", "query"}, url.Values{"workflow_id": {runID}}, nil)
	if err != nil {
		return nil, err
	}
	var answer struct {
		QueryResult json.RawMessage `json:"queryResult"`
	}
	if err = json.Unmarshal(content, &answer); err == nil && len(answer.QueryResult) > 0 {
		return answer.QueryResult, nil
	}
	return content, nil
}

// flowAnswer is what every tool returns: where the run stands and, once it ended, its result.
type flowAnswer struct {
	Flow   string          `json:"flow"`
	RunID  string          `json:"run_id"`
	Status string          `json:"status"`
	Result json.RawMessage `json:"result,omitempty"`
	Next   string          `json:"next,omitempty"`
}

// await follows a run for at most wait and returns its result if it ended in that time.
func (c *flowsClient) await(ctx context.Context, f flow, runID string, wait time.Duration) (*flowAnswer, error) {
	deadline := time.Now().Add(wait)
	for {
		state, err := c.status(ctx, f, runID)
		if err != nil {
			return nil, err
		}
		answer := &flowAnswer{Flow: f.name, RunID: runID, Status: state}
		if state == statusCompleted {
			if answer.Result, err = c.result(ctx, f, runID); err != nil {
				return nil, err
			}
			return answer, nil
		}
		if state != statusRunning {
			answer.Next = "The run ended without a result; open it in the orchestrator to see why."
			return answer, nil
		}
		if !time.Now().Add(c.poll).Before(deadline) {
			answer.Next = fmt.Sprintf("Still running. Call nro_flow_result with flow %q and this run_id to get the result.", f.name)
			return answer, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.poll):
		}
	}
}
