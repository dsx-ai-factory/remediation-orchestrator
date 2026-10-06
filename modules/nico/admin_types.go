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

// keeping the admin types separate as there is an expectation that these will
// get retired eventually when we retire "forge" sites and all capabilities are
// exposed through the NICo REST API.

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
)

// MachineInterface is a subset of a NICo MachineInterface, providing
// only properties that are used by admin-automation functions
type MachineInterface struct {
	ID         string   `json:"id,omitempty"`
	Hostname   string   `json:"hostname,omitempty"`
	IsPrimary  bool     `json:"is_primary,omitempty"`
	MACAddress string   `json:"mac_address,omitempty"`
	Address    []string `json:"address,omitempty"`
}

func (m *MachineInterface) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":          scriptrt.MakeStarValue("The unique ID of the interface", m.ID),
		"hostname":    scriptrt.MakeStarValue("The hostname associated with the interface", m.Hostname),
		"is_primary":  scriptrt.MakeStarValue("Indicates if this is the primary interface of a machine in NICo", m.IsPrimary),
		"mac_address": scriptrt.MakeStarValue("The MAC address for the interface", m.MACAddress),
		"address":     scriptrt.MakeStarValue("The list of associated IP addresses for the interface", m.Address),
	}
}

// Label is a key-value pair as it is used in MachineMetadata and other
// NICo types.
type Label struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (s *Label) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"key":   scriptrt.MakeStarValue("The key name for the label", s.Key),
		"value": scriptrt.MakeStarValue("The value for the label", s.Value),
	}
}

// MachineMetadata defines metadata for a NICo machines as set by expected
// machines.
type MachineMetadata struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Labels      []*Label `json:"labels,omitempty"`
}

func (s *MachineMetadata) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"name":        scriptrt.MakeStarValue("The name for a NICo machine", s.Name),
		"description": scriptrt.MakeStarValue("The description for a NICo machine", s.Description),
		"labels":      scriptrt.MakeStarValue("A list of key-value pairs associated with a NICo machine", s.Labels),
	}
}

// StateSLA defines the service level agreement of a machine in a
// particular NICo state.
type StateSLA struct {
	SLASeconds          int64 `json:"sla_seconds,omitempty"`
	TimeInStateAboveSLA bool  `json:"time_in_state_above_sla,omitempty"`
}

func (s *StateSLA) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"sla_seconds":             scriptrt.MakeStarValue("Defines the maximum number of seconds a machine shall remain in its current state", s.SLASeconds),
		"time_in_state_above_sla": scriptrt.MakeStarValue("Indicates if a machine has exceeded the SLA for its current state", s.TimeInStateAboveSLA),
	}
}

// SourceRef is a a pointer to a location to the source code
// relative to the source repository root.
type SourceRef struct {
	File string `json:"file,omitempty"`
	Line int32  `json:"line,omitempty"`
}

func (s *SourceRef) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"file": scriptrt.MakeStarValue("Path to the source file", s.File),
		"line": scriptrt.MakeStarValue("Line number in the source file", s.Line),
	}
}

// StateReason represents administrator-level information for the
// current state and source references for the handler outcome.
type StateReason struct {
	Outcome    string     `json:"outcome,omitempty"`
	OutcomeMsg string     `json:"outcome_msg,omitempty"`
	SourceRef  *SourceRef `json:"source_ref,omitempty"`
}

func (s *StateReason) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"outcome":     scriptrt.MakeStarValue("The state handler outcome", s.Outcome),
		"outcome_msg": scriptrt.MakeStarValue("The state handler outcome description", s.OutcomeMsg),
		"source_ref":  scriptrt.MakeStarValue("Reference to the source code responsible for the handler outcome", s.SourceRef),
	}
}

type AdminListMachinesArgs struct {
	DataHall      string `json:"data_hall,omitempty"`
	OnlyUnhealthy bool   `json:"only_unhealthy,omitempty"`
	OnlyAboveSLA  bool   `json:"only_above_sla,omitempty"`
}

type AdminListMachinesResult struct {
	Success        bool            `json:"success"`
	PartialFailure bool            `json:"partial_failure,omitempty"`
	Error          string          `json:"error,omitempty"`
	Cluster        string          `json:"cluster,omitempty"`
	Machines       []*AdminMachine `json:"machines,omitempty"`
	Count          int             `json:"count"`
}

func (r *AdminListMachinesResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":         scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"partial_failure": scriptrt.MakeStarValue("Retained for compatibility; always false because a call lists exactly one data hall", r.PartialFailure),
		"error":           scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":         scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machines":        scriptrt.MakeStarValue("Machines returned by NICo", r.Machines),
		"count":           scriptrt.MakeStarValue("len(machines)", r.Count),
	}
}

// AdminMachine is a representation of a machine through the admin interface
// mapping to objects as provided in the nico-admin-cli.
type AdminMachine struct {
	ID          string              `json:"id"`
	State       string              `json:"state"`
	StateReason *StateReason        `json:"state_reason,omitempty"`
	StateSLA    *StateSLA           `json:"state_sla,omitempty"`
	Metadata    *MachineMetadata    `json:"metadata,omitempty"`
	Interfaces  []*MachineInterface `json:"interfaces,omitempty"`
	Health      *Health             `json:"health,omitempty"`

	// DataHall is set by the module after retrieval to identify which
	// data hall cluster this machine belongs to.
	DataHall string `json:"dataHall,omitempty"`
}

func (m *AdminMachine) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":           scriptrt.MakeStarValue("NICo machine ID (UUID-ish)", m.ID),
		"state":        scriptrt.MakeStarValue("Lifecycle status", m.State),
		"state_reason": scriptrt.MakeStarValue("Lifecycle status explanation", m.StateReason),
		"state_sla":    scriptrt.MakeStarValue("Service Level Agreement for the machine's current state", m.StateSLA),
		"metadata":     scriptrt.MakeStarValue("Metadata associated with a NICo machine", m.Metadata),
		"interfaces":   scriptrt.MakeStarValue("The list of interfaces for the NICo machine", m.Interfaces),
		"health":       scriptrt.MakeStarValue("Health information for a NICo machine", m.Health),
		"data_hall":    scriptrt.MakeStarValue("Data hall cluster label", m.DataHall),
	}
}

type AdminPowerArgs struct {
	MachineID                   string `json:"machine_id"`
	Action                      string `json:"action"`
	DataHall                    string `json:"data_hall,omitempty"`
	AcknowledgeAttachedInstance bool   `json:"acknowledge_attached_instance,omitempty"`
}

type AdminPowerResult struct {
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	MachineID string `json:"machine_id,omitempty"`
	Action    string `json:"action,omitempty"`
}

func (r *AdminPowerResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"success":    scriptrt.MakeStarValue("Whether the call succeeded", r.Success),
		"error":      scriptrt.MakeStarValue("Error message if failed", r.Error),
		"cluster":    scriptrt.MakeStarValue("Source cluster label", r.Cluster),
		"machine_id": scriptrt.MakeStarValue("Target machine id", r.MachineID),
		"action":     scriptrt.MakeStarValue("Power action sent", r.Action),
	}
}

func readMachineHealth(machine *nicopb.Machine) *Health {
	if machine == nil {
		return nil
	}

	// handle deprectation and transition to new versions. First check the
	// new location and then the deprecated location.
	var healthReport *nicopb.HealthReport
	if machine.Status != nil && machine.Status.Health != nil {
		healthReport = machine.Status.Health
	}
	if healthReport == nil && machine.Health != nil {
		healthReport = machine.Health
	}
	if healthReport == nil {
		return &Health{
			Source:         "unknown",
			SuccessesCount: 0,
			Alerts:         []*Alert{},
		}
	}

	var alerts []*Alert
	for _, a := range healthReport.Alerts {
		if a != nil {
			alerts = append(alerts, &Alert{
				ID:              a.Id,
				Target:          optionalStringToString(a.Target),
				Message:         a.Message,
				Classifications: a.Classifications,
			})
		}
	}

	return &Health{
		Source:         healthReport.Source,
		SuccessesCount: len(healthReport.Successes),
		Alerts:         alerts,
	}
}

func readMachineInterfaces(machine *nicopb.Machine) []*MachineInterface {
	if machine == nil {
		return nil
	}

	var allInterfaces []*MachineInterface

	// handle deprectation and transition to new versions. First check the
	// new location and then the deprecated location.
	var sourceInterfaces []*nicopb.MachineInterface

	if machine.Status != nil && machine.Status.Interfaces != nil {
		sourceInterfaces = machine.Status.Interfaces
	}
	if sourceInterfaces == nil && machine.Interfaces != nil {
		sourceInterfaces = machine.Interfaces
	}
	if sourceInterfaces == nil {
		return nil
	}

	for _, i := range sourceInterfaces {
		allInterfaces = append(allInterfaces, &MachineInterface{
			ID:         i.Id.Value,
			Hostname:   i.Hostname,
			Address:    i.Address,
			MACAddress: i.MacAddress,
			IsPrimary:  i.PrimaryInterface,
		})
	}

	return allInterfaces
}

// convertStateSLA converts a NICo defined StateSLA to the Starlark
// compatible type
func convertStateSLA(sla *nicopb.StateSla) *StateSLA {
	// if there is no SLA (should not happen), return a default and that
	// the machine has not exceeded the SLA (as this is impossible)
	if sla == nil || sla.Sla == nil {
		return &StateSLA{
			SLASeconds:          0,
			TimeInStateAboveSLA: false,
		}
	}

	// the SLA is a "Duration" with seconds and nanoseconds. Since the SLA
	// is never as granular as nanoseconds, we can simply drop them and just
	// work with seconds for simplicity.
	return &StateSLA{
		SLASeconds:          sla.Sla.Seconds,
		TimeInStateAboveSLA: sla.TimeInStateAboveSla,
	}
}

// convertMachineMetadata converts a NICo defined Metadata type to the
// Starlark compatible type
func convertMachineMetadata(metadata *nicopb.Metadata) *MachineMetadata {
	if metadata == nil {
		return nil
	}

	var allLabels []*Label
	for _, label := range metadata.Labels {
		if label != nil {
			allLabels = append(allLabels, &Label{
				Key:   label.Key,
				Value: optionalStringToString(label.Value),
			})
		}
	}

	return &MachineMetadata{
		Name:        metadata.Name,
		Description: metadata.Description,
		Labels:      allLabels,
	}
}

// readStateReason reads the StateReason property from a machine and
// converts it to a Starlark compatible type.
func readStateReason(machine *nicopb.Machine) *StateReason {
	if machine == nil || machine.StateReason == nil {
		return nil
	}

	var sourceRef *SourceRef
	if machine.StateReason.SourceRef != nil {
		sourceRef = &SourceRef{
			File: machine.StateReason.SourceRef.File,
			Line: machine.StateReason.SourceRef.Line,
		}
	}

	return &StateReason{
		Outcome:    stateOutcomeToString(machine.StateReason.Outcome),
		OutcomeMsg: optionalStringToString(machine.StateReason.OutcomeMsg),
		SourceRef:  sourceRef,
	}
}

// stateOutcomeToString converts the ControllerStateOutcome enum to
// a human-readable string.
func stateOutcomeToString(outcome nicopb.ControllerStateOutcome) string {
	switch outcome {
	case nicopb.ControllerStateOutcome_DO_NOTHING:
		return "Do nothing"
	case nicopb.ControllerStateOutcome_WAIT:
		return "Wait"
	case nicopb.ControllerStateOutcome_ERROR:
		return "Error"
	case nicopb.ControllerStateOutcome_TRANSITION:
		return "Transition"
	case nicopb.ControllerStateOutcome_TODO:
		return "Todo"
	default:
		return "Unknown"
	}
}

// optionalStringToString is a helper function that converts
// an empty string pointer to an empty string
func optionalStringToString(source *string) string {
	if source != nil {
		return *source
	}
	return ""
}
