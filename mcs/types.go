// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs

import (
	"maps"
	"slices"
	"strings"
	"time"
)

type StateID string

type SlurmState string

const (
	SlurmIdle    SlurmState = "idle"
	SlurmAlloc   SlurmState = "alloc"
	SlurmMixed   SlurmState = "mixed"
	SlurmDrained SlurmState = "drained"
	SlurmDown    SlurmState = "down"
)

type SlurmFlag string

const (
	SlurmFlagDrain      SlurmFlag = "DRAIN"
	SlurmFlagReserved   SlurmFlag = "RESERVED"
	SlurmFlagMaint      SlurmFlag = "MAINT"
	SlurmFlagIgnoreJobs SlurmFlag = "IGNORE_JOBS"
	SlurmFlagOverlap    SlurmFlag = "OVERLAP"
	SlurmFlagDaily      SlurmFlag = "DAILY"
	SlurmFlagWeekly     SlurmFlag = "WEEKLY"
	SlurmFlagReboot     SlurmFlag = "REBOOT"
)

type ReservationState string

const (
	ReservationPending  ReservationState = "PENDING"
	ReservationActive   ReservationState = "ACTIVE"
	ReservationInactive ReservationState = "INACTIVE"
)

// ControlNodeName is the node ID the Slurm control host answers to
const ControlNodeName = "mcs-scontrol"

type ActionKind string

const (
	ActionSSHCommand        ActionKind = "ssh.command"
	ActionObservation       ActionKind = "observation.command"
	ActionNvidiaSMI         ActionKind = "observation.nvidia_smi"
	ActionScontrolShow      ActionKind = "observation.scontrol_show"
	ActionSinfo             ActionKind = "observation.sinfo"
	ActionScontrolPing      ActionKind = "observation.scontrol_ping"
	ActionServiceStatus     ActionKind = "observation.service_status"
	ActionSlurmReservation  ActionKind = "slurm.reservation_update"
	ActionGPUReset          ActionKind = "repair.gpu_reset"
	ActionServiceRestart    ActionKind = "repair.service_restart"
	ActionHealthcheck       ActionKind = "validation.healthcheck"
	ActionDCGMIDiag         ActionKind = "validation.dcgmi_diag"
	ActionSlurmDrain        ActionKind = "slurm.drain"
	ActionSlurmResume       ActionKind = "slurm.resume"
	ActionSlurmReasonUpdate ActionKind = "slurm.reason_update"
	ActionPowerOff          ActionKind = "power.off"
	ActionPowerOn           ActionKind = "power.on"
)

type OutcomeMode string

const (
	OutcomeModeFixedSuccess  OutcomeMode = "fixed_success"
	OutcomeModeFixedFailure  OutcomeMode = "fixed_failure"
	OutcomeModeProbabilistic OutcomeMode = "probabilistic"
)

type ActionOutcome string

const (
	ActionOutcomeNone    ActionOutcome = ""
	ActionOutcomeSuccess ActionOutcome = "success"
	ActionOutcomeFailure ActionOutcome = "failure"
)

type UnmatchedCommandPolicy string

const (
	UnmatchedCommandSilentSuccess UnmatchedCommandPolicy = "silent_success"
	UnmatchedCommandWarn          UnmatchedCommandPolicy = "warn"
	UnmatchedCommandFail          UnmatchedCommandPolicy = "fail"
)

type Fault struct {
	ID        string            `toml:"id"`
	Kind      string            `toml:"kind"`
	Component string            `toml:"component"`
	Metadata  map[string]string `toml:"metadata"`
}

// IsGPUFault reports whether a fault affects the GPU surface. The GPU renderer
// and the action effects that clear FaultedGPUs must agree on this
// classification, so it lives here rather than in the render package.
func IsGPUFault(fault Fault) bool {
	return fault.Kind == "gpu" || containsGPUText(fault.ID) || containsGPUText(fault.Component)
}

func containsGPUText(value string) bool {
	lower := strings.ToLower(value)
	return strings.Contains(lower, "gpu") || strings.Contains(lower, "nvlink") || strings.Contains(lower, "xid")
}

type HealthcheckFailure struct {
	Name   string   `toml:"name"`
	Error  string   `toml:"error"`
	Errors []string `toml:"errors"`
	Action string   `toml:"action"`
}

type NodeState struct {
	ID         string
	Serial     string
	ScenarioID string
	// ScenarioTotalChecks is derived by ClusterState read and snapshot methods
	// from this node's scenario. It is not scenario input; caller-constructed
	// NodeState values leave it zero until read back through ClusterState.
	ScenarioTotalChecks int
	State               StateID
	Domain              string
	Rack                string
	SlurmState          SlurmState
	SlurmFlags          map[SlurmFlag]bool
	DrainReason         string
	Partitions          []string
	Stale               bool
	// PoweredOff is the chassis power state that ipmitool chassis power
	// commands set. A powered-off node does not answer commands.
	PoweredOff bool
	// BootedAt is when chassis power last came on. The zero time means the
	// node has not been power cycled.
	BootedAt        time.Time
	UpdatedAt       time.Time
	LastBusyAt      time.Time
	ReasonChangedAt time.Time
	GPUCount        int
	GPUModel        string
	FaultedGPUs     map[int]bool
	Faults          map[string]Fault
	FailingChecks   map[string]bool
	FailedDetails   map[string]HealthcheckFailure
	Reservations    map[string]bool
	Attempts        map[string]int
	// Tags are the node's tags in the node registry.
	Tags []string

	actionProgress     map[string]int
	actionProgressGaps map[string]int
}

func (n NodeState) Clone() NodeState {
	n.Partitions = slices.Clone(n.Partitions)
	n.Tags = slices.Clone(n.Tags)
	n.SlurmFlags = maps.Clone(n.SlurmFlags)
	n.Faults = maps.Clone(n.Faults)
	for id, fault := range n.Faults {
		fault.Metadata = maps.Clone(fault.Metadata)
		n.Faults[id] = fault
	}
	n.FaultedGPUs = maps.Clone(n.FaultedGPUs)
	n.FailingChecks = maps.Clone(n.FailingChecks)
	n.FailedDetails = maps.Clone(n.FailedDetails)
	for name, detail := range n.FailedDetails {
		detail.Errors = slices.Clone(detail.Errors)
		n.FailedDetails[name] = detail
	}
	n.Reservations = maps.Clone(n.Reservations)
	n.Attempts = maps.Clone(n.Attempts)
	n.actionProgress = maps.Clone(n.actionProgress)
	n.actionProgressGaps = maps.Clone(n.actionProgressGaps)
	return n
}

// DatacenterNodeID returns the node's ID in the node registry: its serial, or
// its ID when it has none.
func (n NodeState) DatacenterNodeID() string {
	if n.Serial != "" {
		return n.Serial
	}
	return n.ID
}

func (n NodeState) HasFault(id string) bool {
	_, ok := n.Faults[id]
	return ok
}

func (n NodeState) IsCheckFailing(check string) bool {
	return n.FailingChecks[check]
}

type Reservation struct {
	Name      string
	Nodes     map[string]bool
	Flags     map[SlurmFlag]bool
	StartTime string
	EndTime   string
	Duration  string
	State     ReservationState
}

func (r Reservation) Clone() Reservation {
	r.Nodes = maps.Clone(r.Nodes)
	r.Flags = maps.Clone(r.Flags)
	return r
}

func (r Reservation) EffectiveState(now time.Time) ReservationState {
	state := r.State
	if state == "" {
		state = ReservationActive
	}
	start, hasStart := parseSlurmTimeAt(r.StartTime, now)
	end, hasEnd := parseSlurmTimeAt(r.EndTime, now)
	if !hasEnd && hasStart && r.Duration != "" {
		if duration, ok := parseSlurmDuration(r.Duration); ok {
			end = start.Add(duration)
			hasEnd = true
		}
	}
	if hasStart && now.Before(start) {
		return ReservationPending
	}
	if hasEnd && !now.Before(end) {
		return ReservationInactive
	}
	return state
}
