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
)

// httpResponseError preserves the HTTP response status so activities can stop
// retrying definitive responses while retrying overload and server failures.
type httpResponseError struct {
	operation  string
	statusCode int
	body       string
}

func (e *httpResponseError) Error() string {
	return fmt.Sprintf("%s: status %d: %s", e.operation, e.statusCode, e.body)
}

// definitiveResponseError marks a response which proves the request reached
// the server but does not satisfy the expected protocol. Retrying a firmware
// or power submission after such a response could create duplicate work.
type definitiveResponseError struct{ msg string }

func (e *definitiveResponseError) Error() string { return e.msg }

// acceptedResponseError is a success response Remediation Orchestrator could not use. The work
// exists; only its identifier is lost.
type acceptedResponseError struct{ msg string }

func (e *acceptedResponseError) Error() string { return e.msg }

// RackFilter narrows a batch rack operation. An empty filter targets every
// rack in the site, which NICo treats as a valid request.
type RackFilter struct {
	Names []string `json:"names,omitempty"`
}

type rackFirmwareUpdateRequest struct {
	SiteID                 string      `json:"siteId"`
	Filter                 *RackFilter `json:"filter,omitempty"`
	Version                *string     `json:"version,omitempty"`
	RuleID                 string      `json:"ruleId,omitempty"`
	OverrideVersionCheck   bool        `json:"overrideVersionCheck,omitempty"`
	OverrideReadinessCheck bool        `json:"overrideReadinessCheck,omitempty"`
}

// firmwareUpdateRequest carries NICo's "targeted firmware version". Despite the
// field name it is not a version number and NICo does not interpret it: it is a
// contract between the operator and the backend. For RMS-backed rack systems it
// is the SOT milestone JSON serialised into this string. Remediation Orchestrator passes it
// through untouched and neither authors nor validates it.
type firmwareUpdateRequest struct {
	SiteID                 string   `json:"siteId"`
	Version                *string  `json:"version,omitempty"`
	Targets                []string `json:"targets,omitempty"`
	RuleID                 string   `json:"ruleId,omitempty"`
	OverrideVersionCheck   bool     `json:"overrideVersionCheck,omitempty"`
	OverrideReadinessCheck bool     `json:"overrideReadinessCheck,omitempty"`
}

type rackPowerRequest struct {
	SiteID                 string      `json:"siteId"`
	Filter                 *RackFilter `json:"filter,omitempty"`
	State                  string      `json:"state"`
	RuleID                 string      `json:"ruleId,omitempty"`
	OverrideReadinessCheck bool        `json:"overrideReadinessCheck,omitempty"`
}

type powerRequest struct {
	SiteID                 string `json:"siteId"`
	State                  string `json:"state"`
	RuleID                 string `json:"ruleId,omitempty"`
	OverrideReadinessCheck bool   `json:"overrideReadinessCheck,omitempty"`
}

// taskIDsResponse is shared by the firmware-update and power-control responses,
// which both return only a list of created task IDs.
type taskIDsResponse struct {
	TaskIDs []string `json:"taskIds"`
}

// ListRacks fetches one page of racks via GET /v2/org/<org>/nico/rack.
// Components carry firmwareVersion and are returned only when
// includeComponents is set, so campaigns must ask for them explicitly.
func (c *client) ListRacks(ctx context.Context, args ListRacksArgs) ([]*Rack, error) {
	query := url.Values{"siteId": {args.SiteID}}
	if args.IncludeComponents {
		query.Set("includeComponents", "true")
	}
	if args.Name != "" {
		query.Set("name", args.Name)
	}
	if args.Manufacturer != "" {
		query.Set("manufacturer", args.Manufacturer)
	}
	setPagination(query, args.PageNumber, args.PageSize)

	var racks []*Rack
	if err := c.doJSON(ctx, "GET", "nico/rack", query, nil, &racks, http.StatusOK); err != nil {
		return nil, err
	}
	return racks, nil
}

// GetRack fetches one rack via GET /v2/org/<org>/nico/rack/<id>.
func (c *client) GetRack(ctx context.Context, rackID, siteID string, includeComponents bool) (*Rack, error) {
	if rackID == "" {
		return nil, &definitiveResponseError{msg: "get_rack: rack id is required"}
	}
	query := url.Values{"siteId": {siteID}}
	if includeComponents {
		query.Set("includeComponents", "true")
	}

	var rack Rack
	if err := c.doJSON(ctx, "GET", "nico/rack/"+url.PathEscape(rackID), query, nil, &rack, http.StatusOK); err != nil {
		return nil, err
	}
	return &rack, nil
}

// ValidateRacks compares expected against actual rack state for the site via
// GET /v2/org/<org>/nico/rack/validation.
func (c *client) ValidateRacks(ctx context.Context, args ValidateRacksArgs) (*RackValidationResult, error) {
	query := url.Values{"siteId": {args.SiteID}}
	if args.Name != "" {
		query.Set("name", args.Name)
	}
	if args.Manufacturer != "" {
		query.Set("manufacturer", args.Manufacturer)
	}

	var result RackValidationResult
	if err := c.doJSON(ctx, "GET", "nico/rack/validation", query, nil, &result, http.StatusOK); err != nil {
		return nil, err
	}
	return &result, nil
}

// ValidateRack validates one rack via GET /v2/org/<org>/nico/rack/<id>/validation.
func (c *client) ValidateRack(ctx context.Context, rackID, siteID string) (*RackValidationResult, error) {
	if rackID == "" {
		return nil, &definitiveResponseError{msg: "validate_rack: rack id is required"}
	}
	query := url.Values{"siteId": {siteID}}

	var result RackValidationResult
	if err := c.doJSON(ctx, "GET", "nico/rack/"+url.PathEscape(rackID)+"/validation", query, nil, &result, http.StatusOK); err != nil {
		return nil, err
	}
	return &result, nil
}

// FirmwareUpdateRack submits a firmware update for one rack. The single-target
// contract requires exactly one returned task ID.
func (c *client) FirmwareUpdateRack(ctx context.Context, args FirmwareUpdateRackArgs) (string, error) {
	const operation = "firmware_update_rack"
	if args.RackID == "" {
		return "", &definitiveResponseError{msg: operation + ": rack id is required"}
	}
	// NICo rejects unknown target names, and requires a version whenever targets
	// narrows the update. Fail here rather than spend a round trip on a 400.
	for _, target := range args.Targets {
		if !isValidFirmwareTarget(target) {
			return "", &definitiveResponseError{msg: fmt.Sprintf(
				"%s: unknown firmware target %q; want one of %v", operation, target, firmwareTargetNames())}
		}
	}
	if len(args.Targets) > 0 && args.Version == "" {
		return "", &definitiveResponseError{msg: operation + ": targets requires version to be set"}
	}
	body := firmwareUpdateRequest{
		SiteID:                 args.SiteID,
		Targets:                args.Targets,
		RuleID:                 args.RuleID,
		OverrideVersionCheck:   args.OverrideVersionCheck,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if args.Version != "" {
		v := args.Version
		body.Version = &v
	}
	taskIDs, err := c.submitTaskRequest(ctx, operation,
		"nico/rack/"+url.PathEscape(args.RackID)+"/firmware", body)
	if err != nil {
		return "", err
	}
	return exactlyOneTaskID(operation, "rack", taskIDs)
}

// FirmwareUpdateRacks submits a firmware update for every rack matching the
// filter. NICo creates one task per targeted rack.
func (c *client) FirmwareUpdateRacks(ctx context.Context, args FirmwareUpdateRacksArgs) ([]string, error) {
	const operation = "firmware_update_racks"
	body := rackFirmwareUpdateRequest{
		SiteID:                 args.SiteID,
		RuleID:                 args.RuleID,
		OverrideVersionCheck:   args.OverrideVersionCheck,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if len(args.RackNames) > 0 {
		body.Filter = &RackFilter{Names: args.RackNames}
	}
	if args.Version != "" {
		v := args.Version
		body.Version = &v
	}
	return c.submitTaskRequest(ctx, operation, "nico/rack/firmware", body)
}

// PowerControlRack applies a power state to one rack.
func (c *client) PowerControlRack(ctx context.Context, args PowerControlRackArgs) (string, error) {
	const operation = "power_cycle_rack"
	if args.RackID == "" {
		return "", &definitiveResponseError{msg: operation + ": rack id is required"}
	}
	if !isValidPowerState(args.State) {
		return "", &definitiveResponseError{msg: fmt.Sprintf("%s: invalid power state %q; want one of %v",
			operation, args.State, validPowerStateNames())}
	}
	taskIDs, err := c.submitTaskRequest(ctx, operation,
		"nico/rack/"+url.PathEscape(args.RackID)+"/power", powerRequest{
			SiteID:                 args.SiteID,
			State:                  args.State,
			RuleID:                 args.RuleID,
			OverrideReadinessCheck: args.OverrideReadinessCheck,
		})
	if err != nil {
		return "", err
	}
	return exactlyOneTaskID(operation, "rack", taskIDs)
}

// PowerControlRacks applies a power state to every rack matching the filter.
func (c *client) PowerControlRacks(ctx context.Context, args PowerControlRacksArgs) ([]string, error) {
	const operation = "power_cycle_racks"
	if !isValidPowerState(args.State) {
		return nil, &definitiveResponseError{msg: fmt.Sprintf("%s: invalid power state %q; want one of %v",
			operation, args.State, validPowerStateNames())}
	}
	body := rackPowerRequest{
		SiteID:                 args.SiteID,
		State:                  args.State,
		RuleID:                 args.RuleID,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if len(args.RackNames) > 0 {
		body.Filter = &RackFilter{Names: args.RackNames}
	}
	return c.submitTaskRequest(ctx, operation, "nico/rack/power", body)
}

// ListRackTasks retrieves one page of tasks for a rack. It leaves pagination
// under workflow control rather than issuing additional requests that could
// observe a changing task collection.
func (c *client) ListRackTasks(ctx context.Context, args ListRackTasksArgs) ([]*Task, error) {
	const operation = "list_rack_tasks"
	if args.RackID == "" {
		return nil, &definitiveResponseError{msg: operation + ": rack id is required"}
	}

	query := url.Values{"siteId": {args.SiteID}}
	if args.ActiveOnly {
		query.Set("activeOnly", "true")
	}
	if args.IncludeReport {
		query.Set("includeReport", "true")
	}
	setPagination(query, args.PageNumber, args.PageSize)

	var tasks []*Task
	if err := c.doJSON(ctx, "GET", "nico/rack/"+url.PathEscape(args.RackID)+"/task",
		query, nil, &tasks, http.StatusOK); err != nil {
		return nil, err
	}
	return tasks, nil
}

// GetTask retrieves one asynchronous NICo task. Firmware and power operations
// both report through it.
func (c *client) GetTask(ctx context.Context, taskID, siteID string) (*Task, error) {
	const operation = "get_task"
	if taskID == "" {
		return nil, &definitiveResponseError{msg: operation + ": task id is required"}
	}

	var task Task
	if err := c.doJSON(ctx, "GET", "nico/task/"+url.PathEscape(taskID),
		url.Values{"siteId": {siteID}}, nil, &task, http.StatusOK); err != nil {
		return nil, err
	}
	if task.ID != taskID {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: HTTP 200 response id %q does not match requested task %q", operation, task.ID, taskID)}
	}
	if !isKnownTaskStatus(task.Status) {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: HTTP 200 response has unknown status %q for task %q", operation, task.Status, taskID)}
	}
	return &task, nil
}

// submitTaskRequest performs a task-creating PATCH. It does not use doJSON
// because task submissions need the response status preserved: an ambiguous
// failure may have already started work, and the activity layer decides what
// is safe to retry.
func (c *client) submitTaskRequest(ctx context.Context, operation, apiPath string, requestBody any) ([]string, error) {
	if relay := c.agentRelay(); relay != nil {
		return relay.submitTaskRequest(ctx, operation, c.scopedAPIPath(apiPath), requestBody)
	}
	tok, err := c.tokens.Token(ctx)
	if err != nil {
		return nil, &notSubmittedError{err: fmt.Errorf("auth: %w", err)}
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return nil, &definitiveResponseError{msg: fmt.Sprintf("%s: encode request: %v", operation, err)}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.apiURL(apiPath, nil), bytes.NewReader(body))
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
	if resp.StatusCode != http.StatusOK {
		bodyText := truncate(respBody, maxErrorResponseBodyBytes)
		if readErr != nil {
			bodyText = fmt.Sprintf("%s (body read error: %v)", bodyText, readErr)
		}
		return nil, &httpResponseError{operation: operation, statusCode: resp.StatusCode, body: bodyText}
	}
	if readErr != nil {
		return nil, &acceptedResponseError{msg: fmt.Sprintf("%s: read HTTP 200 response: %v", operation, readErr)}
	}

	var result taskIDsResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, &acceptedResponseError{msg: fmt.Sprintf("%s: decode HTTP 200 response: %v", operation, err)}
	}
	for i, id := range result.TaskIDs {
		if id == "" {
			return nil, &acceptedResponseError{msg: fmt.Sprintf(
				"%s: NICo returned an empty task id at position %d", operation, i)}
		}
	}
	return result.TaskIDs, nil
}

func exactlyOneTaskID(operation, targetType string, taskIDs []string) (string, error) {
	if len(taskIDs) != 1 {
		return "", &acceptedResponseError{msg: fmt.Sprintf(
			"%s: NICo returned %d task ids for one %s; expected exactly one",
			operation, len(taskIDs), targetType)}
	}
	return taskIDs[0], nil
}
