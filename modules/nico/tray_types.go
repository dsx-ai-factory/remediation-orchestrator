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

// --- NICo tray domain types ---
//
// These mirror the Tray section of the NICo REST reference:
// https://docs.nvidia.com/infra-controller/rest-api-reference
//
// A tray is the unit a firmware bundle actually lands on. Racks are the
// coarser handle; a rack operation fans out to its trays.

const (
	TrayTypeCompute    = "Compute"
	TrayTypeNVSwitch   = "NVSwitch"
	TrayTypePowerShelf = "PowerShelf"
)

func isValidTrayType(trayType string) bool {
	switch trayType {
	case TrayTypeCompute, TrayTypeNVSwitch, TrayTypePowerShelf:
		return true
	default:
		return false
	}
}

// validTrayTypeNames is deterministic so error messages and docs are stable.
func validTrayTypeNames() []string {
	return []string{TrayTypeCompute, TrayTypeNVSwitch, TrayTypePowerShelf}
}

const (
	OperationStatusUnknown      = "Unknown"
	OperationStatusInitializing = "Initializing"
	OperationStatusReady        = "Ready"
	OperationStatusInUse        = "InUse"
	OperationStatusError        = "Error"
	OperationStatusDeleting     = "Deleting"
)

const (
	LeakStatusUnknown = "Unknown"
	LeakStatusNoLeak  = "NoLeak"
	LeakStatusLeaking = "Leaking"
)

// TrayPosition places a tray within its rack. A tray read nests these under
// position; the validation Component reports them as top-level fields.
type TrayPosition struct {
	SlotID  int `json:"slotId,omitempty"`
	TrayIdx int `json:"trayIdx,omitempty"`
	HostID  int `json:"hostId,omitempty"`
}

func (p *TrayPosition) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"slot_id":  scriptrt.MakeStarValue("Slot number of the tray in the rack", p.SlotID),
		"tray_idx": scriptrt.MakeStarValue("Index of the tray within its slot", p.TrayIdx),
		"host_id":  scriptrt.MakeStarValue("Host ID associated with the tray", p.HostID),
	}
}

// Tray is one tray within a rack. FirmwareVersion is what a campaign compares
// against its target milestone, and OperationStatus is the readiness signal a
// script checks before submitting an update.
type Tray struct {
	ID              string        `json:"id,omitempty"`
	ComponentID     string        `json:"componentId,omitempty"`
	RackID          string        `json:"rackId,omitempty"`
	Type            string        `json:"type,omitempty"`
	Name            string        `json:"name,omitempty"`
	Manufacturer    string        `json:"manufacturer,omitempty"`
	Model           string        `json:"model,omitempty"`
	SerialNumber    string        `json:"serialNumber,omitempty"`
	Description     string        `json:"description,omitempty"`
	FirmwareVersion string        `json:"firmwareVersion,omitempty"`
	PowerState      string        `json:"powerState,omitempty"`
	OperationStatus string        `json:"operationStatus,omitempty"`
	LeakStatus      string        `json:"leakStatus,omitempty"`
	Position        *TrayPosition `json:"position,omitempty"`
	BMCs            []*BMCInfo    `json:"bmcs,omitempty"`

	// NVLinkDomainID is null when the rack is not assigned to an NVLink
	// domain, which is distinct from the domain being unknown.
	NVLinkDomainID *string `json:"nvLinkDomainId,omitempty"`
}

func (t *Tray) Attrs() scriptrt.StarDict {
	bmcs := make([]interface{}, len(t.BMCs))
	for i, b := range t.BMCs {
		bmcs[i] = b
	}
	nvLinkDomainID := ""
	if t.NVLinkDomainID != nil {
		nvLinkDomainID = *t.NVLinkDomainID
	}
	return scriptrt.StarDict{
		"id":               scriptrt.MakeStarValue("Tray UUID", t.ID),
		"component_id":     scriptrt.MakeStarValue("Underlying component identifier", t.ComponentID),
		"rack_id":          scriptrt.MakeStarValue("UUID of the rack holding this tray", t.RackID),
		"type":             scriptrt.MakeStarValue("Tray type (Compute, NVSwitch, or PowerShelf)", t.Type),
		"name":             scriptrt.MakeStarValue("Tray name", t.Name),
		"manufacturer":     scriptrt.MakeStarValue("Tray manufacturer", t.Manufacturer),
		"model":            scriptrt.MakeStarValue("Tray model", t.Model),
		"serial_number":    scriptrt.MakeStarValue("Tray serial number", t.SerialNumber),
		"description":      scriptrt.MakeStarValue("Tray description", t.Description),
		"firmware_version": scriptrt.MakeStarValue("Firmware version currently reported by the tray", t.FirmwareVersion),
		"power_state":      scriptrt.MakeStarValue("Current power state", t.PowerState),
		"operation_status": scriptrt.MakeStarValue("Operability phase (Unknown, Initializing, Ready, InUse, Error, or Deleting)", t.OperationStatus),
		"leak_status":      scriptrt.MakeStarValue("Coolant leak status (Unknown, NoLeak, or Leaking)", t.LeakStatus),
		"position":         scriptrt.MakeStarValue("Position of the tray within its rack", t.Position),
		"bmcs":             scriptrt.MakeStarValue("BMCs attached to this tray", bmcs),
		"nvlink_domain_id": scriptrt.MakeStarValue("NVLink domain containing this tray's rack; empty when the rack is not assigned to one", nvLinkDomainID),
		"in_nvlink_domain": scriptrt.MakeStarValue("Whether the rack holding this tray is assigned to an NVLink domain", t.NVLinkDomainID != nil),
		"ready":            scriptrt.MakeStarValue("Whether NICo reports the tray as Ready", t.OperationStatus == OperationStatusReady),
	}
}

// TrayFilter narrows a batch tray operation. An empty filter targets every
// tray in the site, which NICo treats as a valid request.
//
// NICo enforces three constraints on this filter, and the client rejects
// violations before spending a round trip on a 400:
// rack-level and component-level targeting are mutually exclusive, RackID and
// RackName are mutually exclusive, and ComponentIDs requires Type.
type TrayFilter struct {
	RackID       string   `json:"rackId,omitempty"`
	RackName     string   `json:"rackName,omitempty"`
	Type         string   `json:"type,omitempty"`
	ComponentIDs []string `json:"componentIds,omitempty"`
	IDs          []string `json:"ids,omitempty"`
	SlotID       int      `json:"slotId,omitempty"`
}

// --- activity arguments ---

type ListTraysArgs struct {
	DataHall     string   `json:"data_hall"`
	SiteID       string   `json:"site_id"`
	RackID       string   `json:"rack_id,omitempty"`
	RackName     string   `json:"rack_name,omitempty"`
	Type         string   `json:"type,omitempty"`
	ComponentIDs []string `json:"component_ids,omitempty"`
	IDs          []string `json:"ids,omitempty"`
	SlotID       int      `json:"slot_id,omitempty"`
	PageNumber   int      `json:"page_number,omitempty"`
	PageSize     int      `json:"page_size,omitempty"`
}

type GetTrayArgs struct {
	DataHall string `json:"data_hall"`
	TrayID   string `json:"tray_id"`
	SiteID   string `json:"site_id"`
}

type ValidateTraysArgs struct {
	DataHall     string   `json:"data_hall"`
	SiteID       string   `json:"site_id"`
	RackID       string   `json:"rack_id,omitempty"`
	RackName     string   `json:"rack_name,omitempty"`
	Name         string   `json:"name,omitempty"`
	Manufacturer string   `json:"manufacturer,omitempty"`
	Type         string   `json:"type,omitempty"`
	ComponentIDs []string `json:"component_ids,omitempty"`
	SlotID       int      `json:"slot_id,omitempty"`
}

type ValidateTrayArgs struct {
	DataHall string `json:"data_hall"`
	TrayID   string `json:"tray_id"`
	SiteID   string `json:"site_id"`
}

type FirmwareUpdateTrayArgs struct {
	DataHall               string         `json:"data_hall"`
	TrayID                 string         `json:"tray_id"`
	SiteID                 string         `json:"site_id"`
	Version                string         `json:"version,omitempty"`
	Targets                []string       `json:"targets,omitempty"`
	AuthenticationData     map[string]any `json:"authentication_data,omitempty"`
	RuleID                 string         `json:"rule_id,omitempty"`
	OverrideVersionCheck   bool           `json:"override_version_check,omitempty"`
	OverrideReadinessCheck bool           `json:"override_readiness_check,omitempty"`
}

type FirmwareUpdateTraysArgs struct {
	DataHall               string         `json:"data_hall"`
	Filter                 TrayFilter     `json:"filter,omitempty"`
	SiteID                 string         `json:"site_id"`
	Version                string         `json:"version,omitempty"`
	Targets                []string       `json:"targets,omitempty"`
	AuthenticationData     map[string]any `json:"authentication_data,omitempty"`
	RuleID                 string         `json:"rule_id,omitempty"`
	OverrideVersionCheck   bool           `json:"override_version_check,omitempty"`
	OverrideReadinessCheck bool           `json:"override_readiness_check,omitempty"`
}

type PowerControlTrayArgs struct {
	DataHall               string `json:"data_hall"`
	TrayID                 string `json:"tray_id"`
	SiteID                 string `json:"site_id"`
	State                  string `json:"state"`
	RuleID                 string `json:"rule_id,omitempty"`
	OverrideReadinessCheck bool   `json:"override_readiness_check,omitempty"`
}

type PowerControlTraysArgs struct {
	DataHall               string     `json:"data_hall"`
	Filter                 TrayFilter `json:"filter,omitempty"`
	SiteID                 string     `json:"site_id"`
	State                  string     `json:"state"`
	RuleID                 string     `json:"rule_id,omitempty"`
	OverrideReadinessCheck bool       `json:"override_readiness_check,omitempty"`
}
