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
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// trayFirmwareUpdateRequest carries NICo's "targeted firmware version" with the
// same opaque contract as the rack variant: despite the field name it is not a
// version number, and for RMS-backed systems it holds the SOT milestone JSON.
//
// AuthenticationData is NICo's write-only credential blob for firmware bundle
// downloads. NICo has not published a schema for it, so Remediation Orchestrator neither authors
// nor validates it and passes the operator's value through untouched.
type trayFirmwareUpdateRequest struct {
	SiteID                 string         `json:"siteId"`
	Filter                 *TrayFilter    `json:"filter,omitempty"`
	Version                *string        `json:"version,omitempty"`
	Targets                []string       `json:"targets,omitempty"`
	AuthenticationData     map[string]any `json:"authenticationData,omitempty"`
	RuleID                 string         `json:"ruleId,omitempty"`
	OverrideVersionCheck   bool           `json:"overrideVersionCheck,omitempty"`
	OverrideReadinessCheck bool           `json:"overrideReadinessCheck,omitempty"`
}

type trayPowerRequest struct {
	SiteID                 string      `json:"siteId"`
	Filter                 *TrayFilter `json:"filter,omitempty"`
	State                  string      `json:"state"`
	RuleID                 string      `json:"ruleId,omitempty"`
	OverrideReadinessCheck bool        `json:"overrideReadinessCheck,omitempty"`
}

// ListTrays fetches one page of trays via GET /v2/org/<org>/nico/tray.
func (c *client) ListTrays(ctx context.Context, args ListTraysArgs) ([]*Tray, error) {
	const operation = "list_trays"
	filter := TrayFilter{
		RackID: args.RackID, RackName: args.RackName, Type: args.Type,
		ComponentIDs: args.ComponentIDs, IDs: args.IDs, SlotID: args.SlotID,
	}
	if err := validateTrayFilter(operation, filter); err != nil {
		return nil, err
	}

	query := url.Values{"siteId": {args.SiteID}}
	setTrayFilterQuery(query, filter)
	setPagination(query, args.PageNumber, args.PageSize)

	var trays []*Tray
	if err := c.doJSON(ctx, "GET", "nico/tray", query, nil, &trays, http.StatusOK); err != nil {
		return nil, err
	}
	return trays, nil
}

// GetTray fetches one tray via GET /v2/org/<org>/nico/tray/<id>.
func (c *client) GetTray(ctx context.Context, trayID, siteID string) (*Tray, error) {
	const operation = "get_tray"
	if trayID == "" {
		return nil, &definitiveResponseError{msg: operation + ": tray id is required"}
	}

	var tray Tray
	if err := c.doJSON(ctx, "GET", "nico/tray/"+url.PathEscape(trayID),
		url.Values{"siteId": {siteID}}, nil, &tray, http.StatusOK); err != nil {
		return nil, err
	}
	return &tray, nil
}

// ValidateTrays compares expected against actual tray state for the site via
// GET /v2/org/<org>/nico/tray/validation.
func (c *client) ValidateTrays(ctx context.Context, args ValidateTraysArgs) (*RackValidationResult, error) {
	const operation = "validate_trays"
	filter := TrayFilter{
		RackID: args.RackID, RackName: args.RackName, Type: args.Type,
		ComponentIDs: args.ComponentIDs, SlotID: args.SlotID,
	}
	if err := validateTrayFilter(operation, filter); err != nil {
		return nil, err
	}

	query := url.Values{"siteId": {args.SiteID}}
	setTrayFilterQuery(query, filter)
	if args.Name != "" {
		query.Set("name", args.Name)
	}
	if args.Manufacturer != "" {
		query.Set("manufacturer", args.Manufacturer)
	}

	var result RackValidationResult
	if err := c.doJSON(ctx, "GET", "nico/tray/validation", query, nil, &result, http.StatusOK); err != nil {
		return nil, err
	}
	return &result, nil
}

// ValidateTray validates one tray via GET /v2/org/<org>/nico/tray/<id>/validation.
func (c *client) ValidateTray(ctx context.Context, trayID, siteID string) (*RackValidationResult, error) {
	const operation = "validate_tray"
	if trayID == "" {
		return nil, &definitiveResponseError{msg: operation + ": tray id is required"}
	}

	var result RackValidationResult
	if err := c.doJSON(ctx, "GET", "nico/tray/"+url.PathEscape(trayID)+"/validation",
		url.Values{"siteId": {siteID}}, nil, &result, http.StatusOK); err != nil {
		return nil, err
	}
	return &result, nil
}

// FirmwareUpdateTray submits a firmware update for one tray. The single-target
// contract requires exactly one returned task ID.
func (c *client) FirmwareUpdateTray(ctx context.Context, args FirmwareUpdateTrayArgs) (string, error) {
	const operation = "firmware_update_tray"
	if args.TrayID == "" {
		return "", &definitiveResponseError{msg: operation + ": tray id is required"}
	}
	if err := validateFirmwareArgs(operation, args.Version, args.Targets, args.AuthenticationData); err != nil {
		return "", err
	}
	body := trayFirmwareUpdateRequest{
		SiteID:                 args.SiteID,
		Targets:                args.Targets,
		AuthenticationData:     args.AuthenticationData,
		RuleID:                 args.RuleID,
		OverrideVersionCheck:   args.OverrideVersionCheck,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if args.Version != "" {
		v := args.Version
		body.Version = &v
	}
	taskIDs, err := c.submitTaskRequest(ctx, operation,
		"nico/tray/"+url.PathEscape(args.TrayID)+"/firmware", body)
	if err != nil {
		return "", err
	}
	return exactlyOneTaskID(operation, "tray", taskIDs)
}

// FirmwareUpdateTrays submits a firmware update for every tray matching the
// filter. NICo creates one task per targeted rack.
func (c *client) FirmwareUpdateTrays(ctx context.Context, args FirmwareUpdateTraysArgs) ([]string, error) {
	const operation = "firmware_update_trays"
	if err := validateTrayFilter(operation, args.Filter); err != nil {
		return nil, err
	}
	if err := validateFirmwareArgs(operation, args.Version, args.Targets, args.AuthenticationData); err != nil {
		return nil, err
	}
	body := trayFirmwareUpdateRequest{
		SiteID:                 args.SiteID,
		Targets:                args.Targets,
		AuthenticationData:     args.AuthenticationData,
		RuleID:                 args.RuleID,
		OverrideVersionCheck:   args.OverrideVersionCheck,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if !args.Filter.empty() {
		filter := args.Filter
		body.Filter = &filter
	}
	if args.Version != "" {
		v := args.Version
		body.Version = &v
	}
	return c.submitTaskRequest(ctx, operation, "nico/tray/firmware", body)
}

// PowerControlTray applies a power state to one tray.
func (c *client) PowerControlTray(ctx context.Context, args PowerControlTrayArgs) (string, error) {
	const operation = "power_cycle_tray"
	if args.TrayID == "" {
		return "", &definitiveResponseError{msg: operation + ": tray id is required"}
	}
	if !isValidPowerState(args.State) {
		return "", &definitiveResponseError{msg: fmt.Sprintf("%s: invalid power state %q; want one of %v",
			operation, args.State, validPowerStateNames())}
	}
	taskIDs, err := c.submitTaskRequest(ctx, operation,
		"nico/tray/"+url.PathEscape(args.TrayID)+"/power", trayPowerRequest{
			SiteID:                 args.SiteID,
			State:                  args.State,
			RuleID:                 args.RuleID,
			OverrideReadinessCheck: args.OverrideReadinessCheck,
		})
	if err != nil {
		return "", err
	}
	return exactlyOneTaskID(operation, "tray", taskIDs)
}

// PowerControlTrays applies a power state to every tray matching the filter.
func (c *client) PowerControlTrays(ctx context.Context, args PowerControlTraysArgs) ([]string, error) {
	const operation = "power_cycle_trays"
	if !isValidPowerState(args.State) {
		return nil, &definitiveResponseError{msg: fmt.Sprintf("%s: invalid power state %q; want one of %v",
			operation, args.State, validPowerStateNames())}
	}
	if err := validateTrayFilter(operation, args.Filter); err != nil {
		return nil, err
	}
	body := trayPowerRequest{
		SiteID:                 args.SiteID,
		State:                  args.State,
		RuleID:                 args.RuleID,
		OverrideReadinessCheck: args.OverrideReadinessCheck,
	}
	if !args.Filter.empty() {
		filter := args.Filter
		body.Filter = &filter
	}
	return c.submitTaskRequest(ctx, operation, "nico/tray/power", body)
}

func (f TrayFilter) empty() bool {
	return f.RackID == "" && f.RackName == "" && f.Type == "" &&
		len(f.ComponentIDs) == 0 && len(f.IDs) == 0 && f.SlotID == 0
}

// validateTrayFilter enforces the combination rules NICo documents for tray
// filters. Catching them here turns a 400 into an actionable script error.
func validateTrayFilter(operation string, f TrayFilter) error {
	if f.RackID != "" && f.RackName != "" {
		return &definitiveResponseError{msg: operation + ": rack_id and rack_name are mutually exclusive"}
	}
	rackScoped := f.RackID != "" || f.RackName != ""
	componentScoped := len(f.IDs) > 0 || len(f.ComponentIDs) > 0
	if rackScoped && componentScoped {
		return &definitiveResponseError{msg: operation +
			": rack-level filters (rack_id, rack_name) cannot be combined with component-level filters (ids, component_ids)"}
	}
	if len(f.ComponentIDs) > 0 && f.Type == "" {
		return &definitiveResponseError{msg: operation + ": component_ids requires type to be set"}
	}
	if f.Type != "" && !isValidTrayType(f.Type) {
		return &definitiveResponseError{msg: fmt.Sprintf("%s: unknown tray type %q; want one of %v",
			operation, f.Type, validTrayTypeNames())}
	}
	if f.SlotID != 0 && !rackScoped {
		return &definitiveResponseError{msg: operation + ": slot_id requires rack_id or rack_name"}
	}
	return nil
}

// validateFirmwareArgs applies the rules shared by both tray firmware
// endpoints. NICo rejects unknown target names and requires a version whenever
// targets narrows the update.
func validateFirmwareArgs(operation, version string, targets []string, authData map[string]any) error {
	for _, target := range targets {
		if !isValidFirmwareTarget(target) {
			return &definitiveResponseError{msg: fmt.Sprintf(
				"%s: unknown firmware target %q; want one of %v", operation, target, firmwareTargetNames())}
		}
	}
	if len(targets) > 0 && version == "" {
		return &definitiveResponseError{msg: operation + ": targets requires version to be set"}
	}
	// NICo does not accept authentication data on the DPU branch, which takes
	// its firmware from site configuration rather than a downloaded bundle.
	if len(authData) > 0 && isDPUOnly(targets) {
		return &definitiveResponseError{msg: operation +
			": authentication_data is not supported for dpu-only updates"}
	}
	return nil
}

func isDPUOnly(targets []string) bool {
	if len(targets) == 0 {
		return false
	}
	for _, target := range targets {
		if target != "dpu" {
			return false
		}
	}
	return true
}

func setTrayFilterQuery(query url.Values, f TrayFilter) {
	if f.RackID != "" {
		query.Set("rackId", f.RackID)
	}
	if f.RackName != "" {
		query.Set("rackName", f.RackName)
	}
	if f.Type != "" {
		query.Set("type", f.Type)
	}
	for _, componentID := range f.ComponentIDs {
		query.Add("componentId", componentID)
	}
	for _, id := range f.IDs {
		query.Add("id", id)
	}
	if f.SlotID != 0 {
		query.Set("slotId", strconv.Itoa(f.SlotID))
	}
}
