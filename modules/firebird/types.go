// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// BM is a Firebird bare-metal server.
type BM struct {
	ID             string            `json:"id"`              // oss-allow: private-surface Firebird workflow payload schema
	ProjectID      string            `json:"project_id"`      // oss-allow: private-surface Firebird workflow payload schema
	Name           string            `json:"name"`            // oss-allow: private-surface Firebird workflow payload schema
	MACAddress     string            `json:"mac_address"`     // oss-allow: private-surface Firebird workflow payload schema
	SubnetID       string            `json:"subnet_id"`       // oss-allow: private-surface Firebird workflow payload schema
	LifecycleState string            `json:"lifecycle_state"` // oss-allow: private-surface Firebird workflow payload schema
	PowerState     string            `json:"power_state"`     // oss-allow: private-surface Firebird workflow payload schema
	MachineTypeID  string            `json:"machine_type_id"` // oss-allow: private-surface Firebird workflow payload schema
	ImageID        string            `json:"image_id"`        // oss-allow: private-surface Firebird workflow payload schema
	RootDiskWWN    string            `json:"root_disk_wwn"`   // oss-allow: private-surface Firebird workflow payload schema
	IPAddress      string            `json:"ip_address"`      // oss-allow: private-surface Firebird workflow payload schema
	CreatedAt      time.Time         `json:"created_at"`      // oss-allow: private-surface Firebird workflow payload schema
	UpdatedAt      time.Time         `json:"updated_at"`      // oss-allow: private-surface Firebird workflow payload schema
	Tags           map[string]string `json:"tags"`            // oss-allow: private-surface Firebird workflow payload schema
}

// Operation is an asynchronous Firebird operation.
type Operation struct {
	ID           string    `json:"id"`            // oss-allow: private-surface Firebird workflow payload schema
	Action       string    `json:"action"`        // oss-allow: private-surface Firebird workflow payload schema
	EntityType   string    `json:"entity_type"`   // oss-allow: private-surface Firebird workflow payload schema
	ResourceID   string    `json:"resource_id"`   // oss-allow: private-surface Firebird workflow payload schema
	Status       string    `json:"status"`        // oss-allow: private-surface Firebird workflow payload schema
	ErrorCode    string    `json:"error_code"`    // oss-allow: private-surface Firebird workflow payload schema
	ErrorMessage string    `json:"error_message"` // oss-allow: private-surface Firebird workflow payload schema
	CreatedAt    time.Time `json:"created_at"`    // oss-allow: private-surface Firebird workflow payload schema
	UpdatedAt    time.Time `json:"updated_at"`    // oss-allow: private-surface Firebird workflow payload schema
}

// MaintenanceEvent is a Firebird bare-metal maintenance event.
type MaintenanceEvent struct {
	ID            string    `json:"id"`              // oss-allow: private-surface Firebird workflow payload schema
	BMID          string    `json:"bm_id"`           // oss-allow: private-surface Firebird workflow payload schema
	CreatedBy     string    `json:"created_by"`      // oss-allow: private-surface Firebird workflow payload schema
	Code          string    `json:"code"`            // oss-allow: private-surface Firebird workflow payload schema
	Priority      string    `json:"priority"`        // oss-allow: private-surface Firebird workflow payload schema
	Severity      string    `json:"severity"`        // oss-allow: private-surface Firebird workflow payload schema
	Comment       string    `json:"comment"`         // oss-allow: private-surface Firebird workflow payload schema
	Status        string    `json:"status"`          // oss-allow: private-surface Firebird workflow payload schema
	AckPolicy     string    `json:"ack_policy"`      // oss-allow: private-surface Firebird workflow payload schema
	AckStatus     string    `json:"ack_status"`      // oss-allow: private-surface Firebird workflow payload schema
	AckDeadlineAt time.Time `json:"ack_deadline_at"` // oss-allow: private-surface Firebird workflow payload schema
	AckedAt       time.Time `json:"acked_at"`        // oss-allow: private-surface Firebird workflow payload schema
	AckedBy       string    `json:"acked_by"`        // oss-allow: private-surface Firebird workflow payload schema
	CreatedAt     time.Time `json:"created_at"`      // oss-allow: private-surface Firebird workflow payload schema
	UpdatedAt     time.Time `json:"updated_at"`      // oss-allow: private-surface Firebird workflow payload schema
	ClearedAt     time.Time `json:"cleared_at"`      // oss-allow: private-surface Firebird workflow payload schema
	ExternalRef   string    `json:"external_ref"`    // oss-allow: private-surface Firebird workflow payload schema
	ReportedBy    string    `json:"reported_by"`     // oss-allow: private-surface Firebird workflow payload schema
	BypassReason  string    `json:"bypass_reason"`   // oss-allow: private-surface Firebird workflow payload schema
	BypassedAt    time.Time `json:"bypassed_at"`     // oss-allow: private-surface Firebird workflow payload schema
	BypassedBy    string    `json:"bypassed_by"`     // oss-allow: private-surface Firebird workflow payload schema
	TicketURL     string    `json:"ticket_url"`      // oss-allow: private-surface Firebird workflow payload schema
}

func bmFromProto(in *v1.BM) *BM {
	if in == nil {
		return nil
	}
	out := &BM{
		ID:             in.GetId(),
		ProjectID:      in.GetProjectId(),
		Name:           in.GetName(),
		MACAddress:     in.GetMacAddress(),
		SubnetID:       in.GetSubnetId(),
		LifecycleState: in.GetState().String(),
		PowerState:     in.GetPowerState().String(),
		MachineTypeID:  in.GetMachineTypeId(),
		IPAddress:      in.GetIpAddress(),
		Tags:           cloneMap(in.GetTags()),
	}
	if spec := in.GetSpec(); spec != nil {
		out.ImageID = spec.GetImageId()
		out.RootDiskWWN = spec.GetRootDisk().GetWwn()
	}
	out.CreatedAt = timestamp(in.GetCreatedAt())
	out.UpdatedAt = timestamp(in.GetUpdatedAt())
	return out
}

func operationFromProto(in *v1.Operation) *Operation {
	if in == nil {
		return nil
	}
	out := &Operation{
		ID:         in.GetId(),
		Action:     in.GetAction().String(),
		EntityType: in.GetEntityType().String(),
		ResourceID: in.GetResourceId(),
		Status:     in.GetStatus().String(),
		CreatedAt:  timestamp(in.GetCreatedAt()),
		UpdatedAt:  timestamp(in.GetUpdatedAt()),
	}
	if operationError := in.GetError(); operationError != nil {
		out.ErrorCode = operationError.GetCode()
		out.ErrorMessage = operationError.GetMessage()
	}
	return out
}

func maintenanceEventFromProto(in *v1.MaintenanceEvent) *MaintenanceEvent {
	if in == nil {
		return nil
	}
	return &MaintenanceEvent{
		ID:            in.GetId(),
		BMID:          in.GetBmId(),
		CreatedBy:     in.GetCreatedBy().String(),
		Code:          in.GetCode(),
		Priority:      in.GetPriority().String(),
		Severity:      in.GetSeverity().String(),
		Comment:       in.GetComment(),
		Status:        in.GetStatus().String(),
		AckPolicy:     in.GetAckPolicy().String(),
		AckStatus:     in.GetAckStatus().String(),
		AckDeadlineAt: timestamp(in.GetAckDeadlineAt()),
		AckedAt:       timestamp(in.GetAckedAt()),
		AckedBy:       in.GetAckedBy(),
		CreatedAt:     timestamp(in.GetCreatedAt()),
		UpdatedAt:     timestamp(in.GetUpdatedAt()),
		ClearedAt:     timestamp(in.GetClearedAt()),
		ExternalRef:   in.GetExternalRef(),
		ReportedBy:    in.GetReportedBy(),
		BypassReason:  in.GetBypassReason(),
		BypassedAt:    timestamp(in.GetBypassedAt()),
		BypassedBy:    in.GetBypassedBy(),
		TicketURL:     in.GetTicketUrl(),
	}
}

func timestamp(in *timestamppb.Timestamp) time.Time {
	if in == nil {
		return time.Time{}
	}
	return in.AsTime()
}

func cloneMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func bmHostname(bm *BM, hostnameTag string) string {
	if bm == nil || hostnameTag == "" {
		return ""
	}
	return bm.Tags[hostnameTag]
}

// Attrs exposes a BM to Starlark.
func (bm BM) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":              scriptrt.MakeStarValue("Firebird BM ID.", bm.ID),
		"project_id":      scriptrt.MakeStarValue("Firebird project ID.", bm.ProjectID),
		"name":            scriptrt.MakeStarValue("BM name.", bm.Name),
		"mac_address":     scriptrt.MakeStarValue("BM MAC address.", bm.MACAddress),
		"subnet_id":       scriptrt.MakeStarValue("Attached subnet ID.", bm.SubnetID),
		"lifecycle_state": scriptrt.MakeStarValue("BM lifecycle state.", bm.LifecycleState),
		"power_state":     scriptrt.MakeStarValue("BM power state.", bm.PowerState),
		"machine_type_id": scriptrt.MakeStarValue("BM machine type ID.", bm.MachineTypeID),
		"image_id":        scriptrt.MakeStarValue("Provisioned image ID.", bm.ImageID),
		"root_disk_wwn":   scriptrt.MakeStarValue("Root disk WWN.", bm.RootDiskWWN),
		"ip_address":      scriptrt.MakeStarValue("BM IP address.", bm.IPAddress),
		"created_at":      scriptrt.MakeStarValue("Creation timestamp.", bm.CreatedAt),
		"updated_at":      scriptrt.MakeStarValue("Last update timestamp.", bm.UpdatedAt),
		"tags":            scriptrt.MakeStarValue("BM tags.", bm.Tags),
	}
}

// Attrs exposes an Operation to Starlark.
func (op Operation) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":            scriptrt.MakeStarValue("Firebird operation ID.", op.ID),
		"action":        scriptrt.MakeStarValue("Operation action.", op.Action),
		"entity_type":   scriptrt.MakeStarValue("Operation entity type.", op.EntityType),
		"resource_id":   scriptrt.MakeStarValue("Affected resource ID.", op.ResourceID),
		"status":        scriptrt.MakeStarValue("Operation status.", op.Status),
		"error_code":    scriptrt.MakeStarValue("Operation error code.", op.ErrorCode),
		"error_message": scriptrt.MakeStarValue("Operation error message.", op.ErrorMessage),
		"created_at":    scriptrt.MakeStarValue("Creation timestamp.", op.CreatedAt),
		"updated_at":    scriptrt.MakeStarValue("Last update timestamp.", op.UpdatedAt),
	}
}

// Attrs exposes a MaintenanceEvent to Starlark.
func (event MaintenanceEvent) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":              scriptrt.MakeStarValue("Maintenance event ID.", event.ID),
		"bm_id":           scriptrt.MakeStarValue("Associated BM ID.", event.BMID),
		"created_by":      scriptrt.MakeStarValue("Event creator type.", event.CreatedBy),
		"code":            scriptrt.MakeStarValue("Provider event code.", event.Code),
		"priority":        scriptrt.MakeStarValue("Event priority.", event.Priority),
		"severity":        scriptrt.MakeStarValue("Event severity.", event.Severity),
		"comment":         scriptrt.MakeStarValue("Event comment.", event.Comment),
		"status":          scriptrt.MakeStarValue("Event status.", event.Status),
		"ack_policy":      scriptrt.MakeStarValue("Acknowledgement policy.", event.AckPolicy),
		"ack_status":      scriptrt.MakeStarValue("Acknowledgement status.", event.AckStatus),
		"ack_deadline_at": scriptrt.MakeStarValue("Acknowledgement deadline.", event.AckDeadlineAt),
		"acked_at":        scriptrt.MakeStarValue("Acknowledgement timestamp.", event.AckedAt),
		"acked_by":        scriptrt.MakeStarValue("Acknowledging subject.", event.AckedBy),
		"created_at":      scriptrt.MakeStarValue("Creation timestamp.", event.CreatedAt),
		"updated_at":      scriptrt.MakeStarValue("Last update timestamp.", event.UpdatedAt),
		"cleared_at":      scriptrt.MakeStarValue("Clear timestamp.", event.ClearedAt),
		"external_ref":    scriptrt.MakeStarValue("External event reference.", event.ExternalRef),
		"reported_by":     scriptrt.MakeStarValue("Reporting subject.", event.ReportedBy),
		"bypass_reason":   scriptrt.MakeStarValue("Acknowledgement bypass reason.", event.BypassReason),
		"bypassed_at":     scriptrt.MakeStarValue("Bypass timestamp.", event.BypassedAt),
		"bypassed_by":     scriptrt.MakeStarValue("Bypassing subject.", event.BypassedBy),
		"ticket_url":      scriptrt.MakeStarValue("Public provider ticket URL.", event.TicketURL),
	}
}
