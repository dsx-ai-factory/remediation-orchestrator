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
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// --- NICo rack domain types ---
//
// These mirror the Rack and Task sections of the NICo REST reference:
// https://docs.nvidia.com/infra-controller/rest-api-reference

// BMCInfo is a baseboard management controller attached to a rack component.
type BMCInfo struct {
	Type       string `json:"type,omitempty"`
	MacAddress string `json:"macAddress,omitempty"`
	IPAddress  string `json:"ipAddress,omitempty"`
}

func (b *BMCInfo) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"type":        scriptrt.MakeStarValue("BMC type (e.g. BmcTypeHost)", b.Type),
		"mac_address": scriptrt.MakeStarValue("BMC MAC address", b.MacAddress),
		"ip_address":  scriptrt.MakeStarValue("BMC IP address", b.IPAddress),
	}
}

// Component is one component within a rack (compute node, switch, PDU).
// FirmwareVersion is the field a campaign compares against its milestone.
//
// NICo returns this same flat shape from both the rack and the tray validation
// endpoints, which is why it is not named for either. It differs from Tray:
// validation reports slot, tray index, and host as top-level fields, while a
// tray read nests them under position.
type Component struct {
	ID              string     `json:"id,omitempty"`
	ComponentID     string     `json:"componentId,omitempty"`
	RackID          string     `json:"rackId,omitempty"`
	Type            string     `json:"type,omitempty"`
	Name            string     `json:"name,omitempty"`
	SerialNumber    string     `json:"serialNumber,omitempty"`
	Manufacturer    string     `json:"manufacturer,omitempty"`
	Model           string     `json:"model,omitempty"`
	FirmwareVersion string     `json:"firmwareVersion,omitempty"`
	SlotID          int        `json:"slotId,omitempty"`
	TrayIdx         int        `json:"trayIdx,omitempty"`
	HostID          int        `json:"hostId,omitempty"`
	BMCs            []*BMCInfo `json:"bmcs,omitempty"`
	PowerState      string     `json:"powerState,omitempty"`
	OperationStatus string     `json:"operationStatus,omitempty"`
	LeakStatus      string     `json:"leakStatus,omitempty"`
}

func (c *Component) Attrs() scriptrt.StarDict {
	bmcs := make([]interface{}, len(c.BMCs))
	for i, b := range c.BMCs {
		bmcs[i] = b
	}
	return scriptrt.StarDict{
		"id":               scriptrt.MakeStarValue("Component UUID", c.ID),
		"component_id":     scriptrt.MakeStarValue("Underlying component identifier", c.ComponentID),
		"rack_id":          scriptrt.MakeStarValue("UUID of the rack holding this component", c.RackID),
		"type":             scriptrt.MakeStarValue("Component type (e.g. ComponentTypeCompute)", c.Type),
		"name":             scriptrt.MakeStarValue("Component name", c.Name),
		"serial_number":    scriptrt.MakeStarValue("Component serial number", c.SerialNumber),
		"manufacturer":     scriptrt.MakeStarValue("Component manufacturer", c.Manufacturer),
		"model":            scriptrt.MakeStarValue("Component model", c.Model),
		"firmware_version": scriptrt.MakeStarValue("Firmware version currently reported by the component", c.FirmwareVersion),
		"slot_id":          scriptrt.MakeStarValue("Slot index within the rack", c.SlotID),
		"tray_idx":         scriptrt.MakeStarValue("Tray index within the rack", c.TrayIdx),
		"host_id":          scriptrt.MakeStarValue("Host index within the tray", c.HostID),
		"bmcs":             scriptrt.MakeStarValue("BMCs attached to this component", bmcs),
		"power_state":      scriptrt.MakeStarValue("Current power state", c.PowerState),
		"operation_status": scriptrt.MakeStarValue("Operability phase (Unknown, Initializing, Ready, InUse, Error, or Deleting)", c.OperationStatus),
		"leak_status":      scriptrt.MakeStarValue("Coolant leak status (Unknown, NoLeak, or Leaking)", c.LeakStatus),
	}
}

// RackLocation is the physical placement of a rack.
type RackLocation struct {
	Region     string `json:"region,omitempty"`
	Datacenter string `json:"datacenter,omitempty"`
	Room       string `json:"room,omitempty"`
	Position   string `json:"position,omitempty"`
}

func (l *RackLocation) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"region":     scriptrt.MakeStarValue("Region", l.Region),
		"datacenter": scriptrt.MakeStarValue("Datacenter", l.Datacenter),
		"room":       scriptrt.MakeStarValue("Room", l.Room),
		"position":   scriptrt.MakeStarValue("Position within the room", l.Position),
	}
}

// Rack is a physical rack. Components are populated only when the caller asks
// for them, because NICo returns them only when includeComponents is set.
type Rack struct {
	ID           string        `json:"id"`
	Name         string        `json:"name,omitempty"`
	Manufacturer string        `json:"manufacturer,omitempty"`
	Model        string        `json:"model,omitempty"`
	SerialNumber string        `json:"serialNumber,omitempty"`
	Description  string        `json:"description,omitempty"`
	Location     *RackLocation `json:"location,omitempty"`
	Components   []*Component  `json:"components,omitempty"`
}

func (r *Rack) Attrs() scriptrt.StarDict {
	components := make([]interface{}, len(r.Components))
	for i, c := range r.Components {
		components[i] = c
	}
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("Rack UUID", r.ID),
		"name":          scriptrt.MakeStarValue("Rack name", r.Name),
		"manufacturer":  scriptrt.MakeStarValue("Rack manufacturer", r.Manufacturer),
		"model":         scriptrt.MakeStarValue("Rack model", r.Model),
		"serial_number": scriptrt.MakeStarValue("Rack serial number", r.SerialNumber),
		"description":   scriptrt.MakeStarValue("Rack description", r.Description),
		"location":      scriptrt.MakeStarValue("Physical location of the rack", r.Location),
		"components":    scriptrt.MakeStarValue("Rack components; empty unless include_components was set", components),
	}
}

// --- validation ---

const (
	ComponentDiffUnknown    = "Unknown"
	ComponentDiffMissing    = "Missing"
	ComponentDiffUnexpected = "Unexpected"
	ComponentDiffMismatch   = "Mismatch"
)

// FieldDiff is one field that differs between expected and actual state.
type FieldDiff struct {
	FieldName     string `json:"fieldName,omitempty"`
	ExpectedValue string `json:"expectedValue,omitempty"`
	ActualValue   string `json:"actualValue,omitempty"`
}

func (d *FieldDiff) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"field_name":     scriptrt.MakeStarValue("Name of the field that differs (e.g. firmware_version)", d.FieldName),
		"expected_value": scriptrt.MakeStarValue("Value NICo expected", d.ExpectedValue),
		"actual_value":   scriptrt.MakeStarValue("Value actually observed", d.ActualValue),
	}
}

// ComponentDiff is one difference between expected and actual rack state.
type ComponentDiff struct {
	Type        string       `json:"type,omitempty"`
	ID          string       `json:"id,omitempty"`
	ComponentID string       `json:"componentId,omitempty"`
	Expected    *Component   `json:"expected,omitempty"`
	Actual      *Component   `json:"actual,omitempty"`
	FieldDiffs  []*FieldDiff `json:"fieldDiffs,omitempty"`
}

func (d *ComponentDiff) Attrs() scriptrt.StarDict {
	fieldDiffs := make([]interface{}, len(d.FieldDiffs))
	for i, f := range d.FieldDiffs {
		fieldDiffs[i] = f
	}
	return scriptrt.StarDict{
		"type":         scriptrt.MakeStarValue("Diff type (Unknown, Missing, Unexpected, or Mismatch)", d.Type),
		"id":           scriptrt.MakeStarValue("Component UUID", d.ID),
		"component_id": scriptrt.MakeStarValue("Underlying component identifier", d.ComponentID),
		"expected":     scriptrt.MakeStarValue("Expected component state", d.Expected),
		"actual":       scriptrt.MakeStarValue("Actual component state", d.Actual),
		"field_diffs":  scriptrt.MakeStarValue("Per-field differences, populated when type is Mismatch", fieldDiffs),
	}
}

// RackValidationResult is NICo's expected-vs-actual report for one or more racks.
type RackValidationResult struct {
	Diffs           []*ComponentDiff `json:"diffs,omitempty"`
	TotalDiffs      int              `json:"totalDiffs"`
	MissingCount    int              `json:"missingCount"`
	UnexpectedCount int              `json:"unexpectedCount"`
	MismatchCount   int              `json:"mismatchCount"`
	MatchCount      int              `json:"matchCount"`
}

func (r *RackValidationResult) Attrs() scriptrt.StarDict {
	diffs := make([]interface{}, len(r.Diffs))
	for i, d := range r.Diffs {
		diffs[i] = d
	}
	return scriptrt.StarDict{
		"diffs":            scriptrt.MakeStarValue("Individual component differences", diffs),
		"total_diffs":      scriptrt.MakeStarValue("Total number of differences", r.TotalDiffs),
		"missing_count":    scriptrt.MakeStarValue("Number of expected components that are missing", r.MissingCount),
		"unexpected_count": scriptrt.MakeStarValue("Number of components present but not expected", r.UnexpectedCount),
		"mismatch_count":   scriptrt.MakeStarValue("Number of components present in both but with field differences", r.MismatchCount),
		"match_count":      scriptrt.MakeStarValue("Number of components matching expectations", r.MatchCount),
		"clean":            scriptrt.MakeStarValue("Whether validation found no differences at all", r.TotalDiffs == 0),
	}
}

// --- asynchronous tasks ---

const (
	TaskStatusUnknown    = "Unknown"
	TaskStatusPending    = "Pending"
	TaskStatusWaiting    = "Waiting"
	TaskStatusRunning    = "Running"
	TaskStatusSucceeded  = "Succeeded"
	TaskStatusFailed     = "Failed"
	TaskStatusTerminated = "Terminated"
)

func isTerminalTaskStatus(status string) bool {
	switch status {
	case TaskStatusSucceeded, TaskStatusFailed, TaskStatusTerminated:
		return true
	default:
		return false
	}
}

// isKnownTaskStatus fails closed on a status this module does not know. Such a
// status has unknown terminal semantics, and treating it as pending would wait
// silently until timeout.
func isKnownTaskStatus(status string) bool {
	switch status {
	case TaskStatusUnknown, TaskStatusPending, TaskStatusWaiting, TaskStatusRunning,
		TaskStatusSucceeded, TaskStatusFailed, TaskStatusTerminated:
		return true
	default:
		return false
	}
}

// TaskReport is NICo's native versioned execution report for a task.
type TaskReport struct {
	Version int                `json:"version"`
	Stages  []*TaskReportStage `json:"stages"`
	Error   string             `json:"error,omitempty"`
}

func (r *TaskReport) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"version": scriptrt.MakeStarValue("Task report schema version", r.Version),
		"stages":  scriptrt.MakeStarValue("Execution stages in rule order", r.Stages),
		"error":   scriptrt.MakeStarValue("Top-level failure summary", r.Error),
	}
}

// TaskReportStage is one rule stage in a native task report.
type TaskReportStage struct {
	Number     int               `json:"number"`
	Status     string            `json:"status"`
	Steps      []*TaskReportStep `json:"steps"`
	StartedAt  string            `json:"startedAt,omitempty"`
	FinishedAt string            `json:"finishedAt,omitempty"`
	Error      string            `json:"error,omitempty"`
}

func (s *TaskReportStage) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"number":      scriptrt.MakeStarValue("Rule stage number", s.Number),
		"status":      scriptrt.MakeStarValue("Stage execution status", s.Status),
		"steps":       scriptrt.MakeStarValue("Steps in this stage", s.Steps),
		"started_at":  scriptrt.MakeStarValue("When this stage started", s.StartedAt),
		"finished_at": scriptrt.MakeStarValue("When this stage finished", s.FinishedAt),
		"error":       scriptrt.MakeStarValue("Stage failure summary", s.Error),
	}
}

// TaskReportStep is one ordered component step in a native task report.
type TaskReportStep struct {
	ComponentType       string `json:"componentType"`
	Status              string `json:"status"`
	TotalComponents     int    `json:"totalComponents,omitempty"`
	CompletedComponents int    `json:"completedComponents,omitempty"`
	FailedComponents    int    `json:"failedComponents,omitempty"`
	StartedAt           string `json:"startedAt,omitempty"`
	FinishedAt          string `json:"finishedAt,omitempty"`
	Error               string `json:"error,omitempty"`
}

func (s *TaskReportStep) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"component_type":       scriptrt.MakeStarValue("Component class targeted by this step", s.ComponentType),
		"status":               scriptrt.MakeStarValue("Step execution status", s.Status),
		"total_components":     scriptrt.MakeStarValue("Components targeted by this step", s.TotalComponents),
		"completed_components": scriptrt.MakeStarValue("Components completed by this step", s.CompletedComponents),
		"failed_components":    scriptrt.MakeStarValue("Components failed by this step", s.FailedComponents),
		"started_at":           scriptrt.MakeStarValue("When this step started", s.StartedAt),
		"finished_at":          scriptrt.MakeStarValue("When this step finished", s.FinishedAt),
		"error":                scriptrt.MakeStarValue("Step failure summary", s.Error),
	}
}

// Task is the asynchronous task NICo returns from a firmware or power
// operation; both report progress through it.
type Task struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Description string `json:"description,omitempty"`
	Message     string `json:"message,omitempty"`
	// RuleID is the Operation Rule Flow resolved for this task, either because
	// the caller pinned one or because Flow's default resolution picked it.
	RuleID   string      `json:"ruleId,omitempty"`
	Started  string      `json:"started,omitempty"`
	Finished string      `json:"finished,omitempty"`
	Created  string      `json:"created,omitempty"`
	Updated  string      `json:"updated,omitempty"`
	Report   *TaskReport `json:"report,omitempty"`
}

func (t *Task) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("NICo task UUID", t.ID),
		"status":      scriptrt.MakeStarValue("Task status (Unknown, Pending, Waiting, Running, Succeeded, Failed, or Terminated)", t.Status),
		"description": scriptrt.MakeStarValue("Human-readable task description", t.Description),
		"message":     scriptrt.MakeStarValue("Current status or error message", t.Message),
		"rule_id":     scriptrt.MakeStarValue("Operation Rule Flow resolved for this task; empty if not yet recorded", t.RuleID),
		"started":     scriptrt.MakeStarValue("ISO-8601 timestamp when execution started", t.Started),
		"finished":    scriptrt.MakeStarValue("ISO-8601 timestamp when execution finished", t.Finished),
		"created":     scriptrt.MakeStarValue("ISO-8601 timestamp when the task was created", t.Created),
		"updated":     scriptrt.MakeStarValue("ISO-8601 timestamp when the task was last updated", t.Updated),
		"report":      scriptrt.MakeStarValue("Native versioned execution report; absent until NICo supplies one", t.Report),
		"terminal":    scriptrt.MakeStarValue("Whether the task has reached a terminal status", isTerminalTaskStatus(t.Status)),
		"succeeded":   scriptrt.MakeStarValue("Whether the terminal task succeeded", t.Status == TaskStatusSucceeded),
	}
}

// --- power control ---

const (
	PowerStateOn         = "on"
	PowerStateOff        = "off"
	PowerStateCycle      = "cycle"
	PowerStateForceOff   = "forceoff"
	PowerStateForceCycle = "forcecycle"
)

func isValidPowerState(state string) bool {
	switch state {
	case PowerStateOn, PowerStateOff, PowerStateCycle, PowerStateForceOff, PowerStateForceCycle:
		return true
	default:
		return false
	}
}

// validPowerStateNames is deterministic so error messages and docs are stable.
func validPowerStateNames() []string {
	return []string{PowerStateOn, PowerStateOff, PowerStateCycle, PowerStateForceOff, PowerStateForceCycle}
}

// --- activity arguments ---

type ListRacksArgs struct {
	DataHall          string `json:"data_hall"`
	SiteID            string `json:"site_id"`
	IncludeComponents bool   `json:"include_components,omitempty"`
	Name              string `json:"name,omitempty"`
	Manufacturer      string `json:"manufacturer,omitempty"`
	PageNumber        int    `json:"page_number,omitempty"`
	PageSize          int    `json:"page_size,omitempty"`
}

type GetRackArgs struct {
	DataHall          string `json:"data_hall"`
	RackID            string `json:"rack_id"`
	SiteID            string `json:"site_id"`
	IncludeComponents bool   `json:"include_components,omitempty"`
}

type ValidateRacksArgs struct {
	DataHall     string `json:"data_hall"`
	SiteID       string `json:"site_id"`
	Name         string `json:"name,omitempty"`
	Manufacturer string `json:"manufacturer,omitempty"`
}

type ValidateRackArgs struct {
	DataHall string `json:"data_hall"`
	RackID   string `json:"rack_id"`
	SiteID   string `json:"site_id"`
}

// FirmwareTargets are the sub-parts of a tray a firmware update may be narrowed
// to. NICo rejects unknown names, and requires version to be set when targets is
// non-empty. Note `dpu` is deliberately excluded from the "empty means
// everything" default and must be asked for explicitly.
var firmwareTargets = []string{"bmc", "cpld", "bios", "nvos", "pmc", "psu", "dpu"}

func isValidFirmwareTarget(target string) bool {
	for _, known := range firmwareTargets {
		if target == known {
			return true
		}
	}
	return false
}

func firmwareTargetNames() []string { return append([]string(nil), firmwareTargets...) }

type FirmwareUpdateRackArgs struct {
	DataHall               string   `json:"data_hall"`
	RackID                 string   `json:"rack_id"`
	SiteID                 string   `json:"site_id"`
	Version                string   `json:"version,omitempty"`
	Targets                []string `json:"targets,omitempty"`
	RuleID                 string   `json:"rule_id,omitempty"`
	OverrideVersionCheck   bool     `json:"override_version_check,omitempty"`
	OverrideReadinessCheck bool     `json:"override_readiness_check,omitempty"`
}

type FirmwareUpdateRacksArgs struct {
	DataHall               string   `json:"data_hall"`
	RackNames              []string `json:"rack_names,omitempty"`
	SiteID                 string   `json:"site_id"`
	Version                string   `json:"version,omitempty"`
	RuleID                 string   `json:"rule_id,omitempty"`
	OverrideVersionCheck   bool     `json:"override_version_check,omitempty"`
	OverrideReadinessCheck bool     `json:"override_readiness_check,omitempty"`
}

type PowerControlRackArgs struct {
	DataHall               string `json:"data_hall"`
	RackID                 string `json:"rack_id"`
	SiteID                 string `json:"site_id"`
	State                  string `json:"state"`
	RuleID                 string `json:"rule_id,omitempty"`
	OverrideReadinessCheck bool   `json:"override_readiness_check,omitempty"`
}

type PowerControlRacksArgs struct {
	DataHall               string   `json:"data_hall"`
	RackNames              []string `json:"rack_names,omitempty"`
	SiteID                 string   `json:"site_id"`
	State                  string   `json:"state"`
	RuleID                 string   `json:"rule_id,omitempty"`
	OverrideReadinessCheck bool     `json:"override_readiness_check,omitempty"`
}

// ListRackTasksArgs identifies a rack and controls the single task-history page
// retrieved from NICo. Zero pagination values select the client defaults.
type ListRackTasksArgs struct {
	DataHall      string `json:"data_hall"`
	RackID        string `json:"rack_id"`
	SiteID        string `json:"site_id"`
	ActiveOnly    bool   `json:"active_only,omitempty"`
	IncludeReport bool   `json:"include_report,omitempty"`
	PageNumber    int    `json:"page_number,omitempty"`
	PageSize      int    `json:"page_size,omitempty"`
}

type GetTaskArgs struct {
	DataHall string `json:"data_hall"`
	TaskID   string `json:"task_id"`
	SiteID   string `json:"site_id"`
}
