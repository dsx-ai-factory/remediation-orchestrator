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
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

func (m *Module) registerTrayActivities(w worker.Worker, moduleName string) {
	m.listTraysActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_trays",
		m.activities.ListTraysActivity, temporalutil.DefaultFastTimeout,
	)
	m.getTrayActFn = temporalutil.RegisterActivity(
		w, moduleName, "get_tray",
		m.activities.GetTrayActivity, temporalutil.DefaultFastTimeout,
	)
	m.validateTraysActFn = temporalutil.RegisterActivity(
		w, moduleName, "validate_trays",
		m.activities.ValidateTraysActivity, temporalutil.DefaultFastTimeout,
	)
	m.validateTrayActFn = temporalutil.RegisterActivity(
		w, moduleName, "validate_tray",
		m.activities.ValidateTrayActivity, temporalutil.DefaultFastTimeout,
	)
	m.firmwareUpdateTrayActFn = temporalutil.RegisterActivity(
		w, moduleName, "firmware_update_tray",
		m.activities.FirmwareUpdateTrayActivity, temporalutil.DefaultFastTimeout,
	)
	m.firmwareUpdateTraysActFn = temporalutil.RegisterActivity(
		w, moduleName, "firmware_update_trays",
		m.activities.FirmwareUpdateTraysActivity, temporalutil.DefaultFastTimeout,
	)
	m.powerControlTrayActFn = temporalutil.RegisterActivity(
		w, moduleName, "power_cycle_tray",
		m.activities.PowerControlTrayActivity, temporalutil.DefaultFastTimeout,
	)
	m.powerControlTraysActFn = temporalutil.RegisterActivity(
		w, moduleName, "power_cycle_trays",
		m.activities.PowerControlTraysActivity, temporalutil.DefaultFastTimeout,
	)
}

func trayStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A NICo tray", &Tray{}),
		scriptrt.MakeStarType("Position of a tray within its rack", &TrayPosition{}),
	}
}

// trayFilterFromArgs builds the batch filter from the flat binding arguments.
// Validation lives in the client so both the batch and the list paths enforce
// the same rules, and so a script error names the same constraint NICo would.
func trayFilterFromArgs(rackID, rackName, trayType string, componentIDs, ids []string, slotID int) TrayFilter {
	return TrayFilter{
		RackID: rackID, RackName: rackName, Type: trayType,
		ComponentIDs: componentIDs, IDs: ids, SlotID: slotID,
	}
}

// addTrayBindings inserts the tray surface directly into the module dict.
//
// It assigns rather than returning a dict to be merged, for the same reason
// addRackBindings does: ranging over a returned map in workflow code trips the
// workflowcheck analyzer, and assignment keeps every binding name in one place.
func (m *Module) addTrayBindings(dict scriptrt.StarDict) {
	dict["TRAY_TYPE_COMPUTE"] = scriptrt.MakeStarValue("Tray type: compute tray", TrayTypeCompute)
	dict["TRAY_TYPE_NVSWITCH"] = scriptrt.MakeStarValue("Tray type: NVSwitch tray", TrayTypeNVSwitch)
	dict["TRAY_TYPE_POWER_SHELF"] = scriptrt.MakeStarValue("Tray type: power shelf", TrayTypePowerShelf)

	dict["OPERATION_STATUS_UNKNOWN"] = scriptrt.MakeStarValue("Tray operability phase: unknown", OperationStatusUnknown)
	dict["OPERATION_STATUS_INITIALIZING"] = scriptrt.MakeStarValue("Tray operability phase: initializing", OperationStatusInitializing)
	dict["OPERATION_STATUS_READY"] = scriptrt.MakeStarValue("Tray operability phase: ready", OperationStatusReady)
	dict["OPERATION_STATUS_IN_USE"] = scriptrt.MakeStarValue("Tray operability phase: in use", OperationStatusInUse)
	dict["OPERATION_STATUS_ERROR"] = scriptrt.MakeStarValue("Tray operability phase: error", OperationStatusError)
	dict["OPERATION_STATUS_DELETING"] = scriptrt.MakeStarValue("Tray operability phase: deleting", OperationStatusDeleting)

	dict["LEAK_STATUS_UNKNOWN"] = scriptrt.MakeStarValue("Coolant leak status: unknown", LeakStatusUnknown)
	dict["LEAK_STATUS_NO_LEAK"] = scriptrt.MakeStarValue("Coolant leak status: not leaking", LeakStatusNoLeak)
	dict["LEAK_STATUS_LEAKING"] = scriptrt.MakeStarValue("Coolant leak status: leaking", LeakStatusLeaking)

	dict["list_trays"] = scriptrt.MakeStarFn(
		"List NICo trays in a site. Each tray carries firmware_version, which is what a campaign compares "+
			"against its target milestone, and operation_status, which reports whether the tray is ready to be updated. "+
			"Rack-level filters (rack_id, rack_name) cannot be combined with tray-level filters (ids, component_ids).",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "rack_id", Doc: "Optional rack UUID filter. Mutually exclusive with rack_name.", Optional: true, Default: ""},
			{Name: "rack_name", Doc: "Optional rack name filter. Mutually exclusive with rack_id.", Optional: true, Default: ""},
			{Name: "type", Doc: "Optional tray type filter: Compute, NVSwitch, or PowerShelf.", Optional: true, Default: ""},
			{Name: "component_ids", Doc: "Optional component identifiers to filter on. Requires type.", Optional: true, Default: []string{}},
			{Name: "ids", Doc: "Optional tray UUIDs to filter on.", Optional: true, Default: []string{}},
			{Name: "slot_id", Doc: "Optional rack slot to restrict to. Requires rack_id or rack_name.", Optional: true, Default: 0},
			{Name: "page_number", Doc: "Page number, starting at 1.", Optional: true, Default: 0},
			{Name: "page_size", Doc: "Page size, up to 100.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{{Name: "trays", Doc: "Trays returned by NICo."}},
		func(
			ctx workflow.Context, dataHall, siteID, rackID, rackName, trayType string,
			componentIDs, ids []string, slotID, pageNumber, pageSize int,
		) ([]*Tray, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			trays, err := m.listTraysActFn(ctx, ListTraysArgs{
				DataHall: dataHall,
				SiteID:   siteID, RackID: rackID, RackName: rackName, Type: trayType,
				ComponentIDs: componentIDs, IDs: ids, SlotID: slotID,
				PageNumber: pageNumber, PageSize: pageSize,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_trays activity failed: %w", err)
			}
			return trays.Trays, nil
		},
	)
	dict["get_tray"] = scriptrt.MakeStarFn(
		"Retrieve one NICo tray by UUID.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "tray_id", Doc: "NICo tray UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{{Name: "tray", Doc: "Tray returned by NICo."}},
		func(ctx workflow.Context, dataHall, trayID, siteID string) (*Tray, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			tray, err := m.getTrayActFn(ctx, GetTrayArgs{DataHall: dataHall, TrayID: trayID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("get_tray activity failed: %w", err)
			}
			return tray.Tray, nil
		},
	)
	dict["validate_trays"] = scriptrt.MakeStarFn(
		"Validate trays in a site by comparing NICo's expected component state against actual state. "+
			"An unfiltered call validates every tray in that site.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "rack_id", Doc: "Optional rack UUID filter. Mutually exclusive with rack_name.", Optional: true, Default: ""},
			{Name: "rack_name", Doc: "Optional rack name filter. Mutually exclusive with rack_id.", Optional: true, Default: ""},
			{Name: "name", Doc: "Optional tray name filter.", Optional: true, Default: ""},
			{Name: "manufacturer", Doc: "Optional manufacturer filter.", Optional: true, Default: ""},
			{Name: "type", Doc: "Optional tray type filter: Compute, NVSwitch, or PowerShelf.", Optional: true, Default: ""},
			{Name: "component_ids", Doc: "Optional component identifiers to filter on. Requires type.", Optional: true, Default: []string{}},
			{Name: "slot_id", Doc: "Optional rack slot to restrict to. Requires rack_id or rack_name.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{{Name: "validation", Doc: "Expected-versus-actual report returned by NICo."}},
		func(
			ctx workflow.Context, dataHall, siteID, rackID, rackName, name, manufacturer, trayType string,
			componentIDs []string, slotID int,
		) (*RackValidationResult, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			validation, err := m.validateTraysActFn(ctx, ValidateTraysArgs{
				DataHall: dataHall,
				SiteID:   siteID, RackID: rackID, RackName: rackName, Name: name, Manufacturer: manufacturer,
				Type: trayType, ComponentIDs: componentIDs, SlotID: slotID,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("validate_trays activity failed: %w", err)
			}
			return validation.Validation, nil
		},
	)
	dict["validate_tray"] = scriptrt.MakeStarFn(
		"Validate one tray by comparing NICo's expected component state against actual state.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "tray_id", Doc: "NICo tray UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{{Name: "validation", Doc: "Expected-versus-actual report returned by NICo."}},
		func(ctx workflow.Context, dataHall, trayID, siteID string) (*RackValidationResult, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			validation, err := m.validateTrayActFn(ctx, ValidateTrayArgs{DataHall: dataHall, TrayID: trayID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("validate_tray activity failed: %w", err)
			}
			return validation.Validation, nil
		},
	)
	dict["firmware_update_tray"] = scriptrt.MakeStarFn(
		"Start a firmware update for one NICo tray and return its task ID. "+
			"The valid targets depend on tray type: NVSwitch accepts bmc, cpld, bios, and nvos; "+
			"PowerShelf accepts pmc and psu; Compute accepts bmc and bios.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "tray_id", Doc: "NICo tray UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "version", Doc: "Optional NICo targeted firmware version. This is an opaque string, not a version number: for RMS-backed rack systems it carries the SOT milestone JSON itself. Empty uses NICo's configured desired version.", Optional: true, Default: ""},
			{Name: "targets", Doc: "Optional subset of tray sub-parts to update: bmc, cpld, bios, nvos, pmc, psu, dpu. Empty updates the whole bundle, except dpu which must be named explicitly. Requires version.", Optional: true, Default: []string{}},
			{Name: "authentication_data", Doc: "Optional credentials NICo uses to download the firmware bundle. NICo has not published a schema, so Maestro passes this through untouched and does not validate it. Not supported for dpu-only updates.", Optional: true, Default: map[string]any{}},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_version_check", Doc: "Ask the firmware backend to bypass version comparison, allowing same-version reapplication and supported downgrades. Does not bypass readiness checks.", Optional: true, Default: false},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_id", Doc: "The one task ID returned for this tray."},
		},
		func(
			ctx workflow.Context, dataHall, trayID, siteID, version string, targets []string,
			authenticationData map[string]any, ruleID string,
			overrideVersionCheck, overrideReadinessCheck bool,
		) (string, error) {
			if err := validateSiteID(siteID); err != nil {
				return "", err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return "", err
			}
			taskID, err := m.firmwareUpdateTrayActFn(ctx, FirmwareUpdateTrayArgs{
				DataHall: dataHall,
				TrayID:   trayID, SiteID: siteID, Version: version, Targets: targets,
				AuthenticationData:     authenticationData,
				RuleID:                 ruleID,
				OverrideVersionCheck:   overrideVersionCheck,
				OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return "", fmt.Errorf("firmware_update_tray activity failed: %w", err)
			}
			return taskID.TaskID, nil
		},
	)
	dict["firmware_update_trays"] = scriptrt.MakeStarFn(
		"Start a firmware update for several NICo trays, returning one task ID per targeted tray. "+
			"An unfiltered call targets every tray in the site. Rack-level filters (rack_id, rack_name) "+
			"cannot be combined with tray-level filters (ids, component_ids).",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "rack_id", Doc: "Optional rack UUID to target. Mutually exclusive with rack_name.", Optional: true, Default: ""},
			{Name: "rack_name", Doc: "Optional rack name to target. Mutually exclusive with rack_id.", Optional: true, Default: ""},
			{Name: "type", Doc: "Optional tray type filter: Compute, NVSwitch, or PowerShelf.", Optional: true, Default: ""},
			{Name: "component_ids", Doc: "Optional component identifiers to target. Requires type.", Optional: true, Default: []string{}},
			{Name: "ids", Doc: "Optional tray UUIDs to target.", Optional: true, Default: []string{}},
			{Name: "slot_id", Doc: "Optional rack slot to restrict to. Requires rack_id or rack_name.", Optional: true, Default: 0},
			{Name: "version", Doc: "Optional NICo targeted firmware version. This is an opaque string, not a version number: for RMS-backed rack systems it carries the SOT milestone JSON itself. Empty uses NICo's configured desired version.", Optional: true, Default: ""},
			{Name: "targets", Doc: "Optional subset of tray sub-parts to update: bmc, cpld, bios, nvos, pmc, psu, dpu. Empty updates the whole bundle, except dpu which must be named explicitly. Requires version.", Optional: true, Default: []string{}},
			{Name: "authentication_data", Doc: "Optional credentials NICo uses to download the firmware bundle. NICo has not published a schema, so Maestro passes this through untouched and does not validate it. Not supported for dpu-only updates.", Optional: true, Default: map[string]any{}},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_version_check", Doc: "Ask the firmware backend to bypass version comparison, allowing same-version reapplication and supported downgrades. Does not bypass readiness checks.", Optional: true, Default: false},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_ids", Doc: "Task IDs returned by NICo, one per targeted tray."},
		},
		func(
			ctx workflow.Context, dataHall, siteID, rackID, rackName, trayType string,
			componentIDs, ids []string, slotID int, version string, targets []string,
			authenticationData map[string]any, ruleID string,
			overrideVersionCheck, overrideReadinessCheck bool,
		) ([]string, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.firmwareUpdateTraysActFn(ctx, FirmwareUpdateTraysArgs{
				DataHall: dataHall,
				Filter:   trayFilterFromArgs(rackID, rackName, trayType, componentIDs, ids, slotID),
				SiteID:   siteID,
				Version:  version, Targets: targets,
				AuthenticationData:     authenticationData,
				RuleID:                 ruleID,
				OverrideVersionCheck:   overrideVersionCheck,
				OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("firmware_update_trays activity failed: %w", err)
			}
			return result.TaskIDs, nil
		},
	)
	dict["power_cycle_tray"] = scriptrt.MakeStarFn(
		"Apply a power state to one NICo tray and return its task ID. "+
			"NICo owns the hardware choreography; this only expresses the intent.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "tray_id", Doc: "NICo tray UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "state", Doc: "Power state: on, off, cycle, forceoff, or forcecycle.", Optional: true, Default: PowerStateCycle},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_id", Doc: "The one task ID returned for this tray."},
		},
		func(ctx workflow.Context, dataHall, trayID, siteID, state, ruleID string, overrideReadinessCheck bool) (string, error) {
			if err := validateSiteID(siteID); err != nil {
				return "", err
			}
			if !isValidPowerState(state) {
				return "", fmt.Errorf("invalid power state %q; want one of %v", state, validPowerStateNames())
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return "", err
			}
			taskID, err := m.powerControlTrayActFn(ctx, PowerControlTrayArgs{
				DataHall: dataHall,
				TrayID:   trayID, SiteID: siteID, State: state,
				RuleID: ruleID, OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return "", fmt.Errorf("power_cycle_tray activity failed: %w", err)
			}
			return taskID.TaskID, nil
		},
	)
	dict["power_cycle_trays"] = scriptrt.MakeStarFn(
		"Apply a power state to several NICo trays, returning one task ID per targeted tray. "+
			"An unfiltered call targets every tray in the site.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "state", Doc: "Power state: on, off, cycle, forceoff, or forcecycle.", Optional: true, Default: PowerStateCycle},
			{Name: "rack_id", Doc: "Optional rack UUID to target. Mutually exclusive with rack_name.", Optional: true, Default: ""},
			{Name: "rack_name", Doc: "Optional rack name to target. Mutually exclusive with rack_id.", Optional: true, Default: ""},
			{Name: "type", Doc: "Optional tray type filter: Compute, NVSwitch, or PowerShelf.", Optional: true, Default: ""},
			{Name: "component_ids", Doc: "Optional component identifiers to target. Requires type.", Optional: true, Default: []string{}},
			{Name: "ids", Doc: "Optional tray UUIDs to target.", Optional: true, Default: []string{}},
			{Name: "slot_id", Doc: "Optional rack slot to restrict to. Requires rack_id or rack_name.", Optional: true, Default: 0},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_ids", Doc: "Task IDs returned by NICo, one per targeted tray."},
		},
		func(
			ctx workflow.Context, dataHall, siteID, state, rackID, rackName, trayType string,
			componentIDs, ids []string, slotID int, ruleID string, overrideReadinessCheck bool,
		) ([]string, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			if !isValidPowerState(state) {
				return nil, fmt.Errorf("invalid power state %q; want one of %v", state, validPowerStateNames())
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.powerControlTraysActFn(ctx, PowerControlTraysArgs{
				DataHall: dataHall,
				Filter:   trayFilterFromArgs(rackID, rackName, trayType, componentIDs, ids, slotID),
				SiteID:   siteID, State: state,
				RuleID: ruleID, OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("power_cycle_trays activity failed: %w", err)
			}
			return result.TaskIDs, nil
		},
	)
}
