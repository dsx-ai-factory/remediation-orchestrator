// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	// NICOMachineStateTopic is the version 1 topic used for NICo machine-state events.
	NICOMachineStateTopic = "NICO/v1/machine/+/state"

	// MachineStateFailed identifies a reported machine-state failure.
	MachineStateFailed = "failed"
)

// MachineStateEvent is a version 1 NICo machine-state event.
type MachineStateEvent struct {
	HostMachineID    string           `json:"machine_id"`
	Timestamp        time.Time        `json:"timestamp"`
	ManagedHostState ManagedHostState `json:"managed_host_state"`
}

// ManagedHostState describes the state NICo reported for a managed component.
type ManagedHostState struct {
	State              string              `json:"state"`
	ComponentMachineID string              `json:"machine_id"`
	Details            MachineStateDetails `json:"details"`
	RetryCount         *int                `json:"retry_count,omitempty"`
}

// MachineStateDetails contains optional context for a managed-host state.
//
// Cause and Source stay raw because NICo encodes enum variants without data as
// strings (for example "noerror") and variants with data as objects (for example
// {"statemachinearea":"mainflow"}).
type MachineStateDetails struct {
	Cause    json.RawMessage `json:"cause,omitempty"`
	FailedAt *time.Time      `json:"failed_at,omitempty"`
	Source   json.RawMessage `json:"source,omitempty"`
}

func (d MachineStateDetails) hasCause(want string) bool {
	var cause string
	if err := json.Unmarshal(d.Cause, &cause); err == nil {
		return cause == want
	}
	var variant map[string]json.RawMessage
	if err := json.Unmarshal(d.Cause, &variant); err != nil || len(variant) != 1 {
		return false
	}
	_, ok := variant[want]
	return ok
}

// ParseMachineStateEvent decodes and validates a version 1 NICo machine-state event.
func ParseMachineStateEvent(payload []byte) (MachineStateEvent, error) {
	return parseMachineStateEvent(payload, false)
}

func parseMachineStateEvent(payload []byte, includeAssignedFailures bool) (MachineStateEvent, error) {
	var event MachineStateEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return MachineStateEvent{}, fmt.Errorf("decode NICo machine-state event: %w", err)
	}

	event.HostMachineID = strings.TrimSpace(event.HostMachineID)
	event.ManagedHostState.State = strings.TrimSpace(event.ManagedHostState.State)
	statePath := "managed_host_state"
	if includeAssignedFailures && event.ManagedHostState.State == "assigned" {
		failure, err := assignedMachineStateFailure(payload)
		if err != nil {
			return MachineStateEvent{}, fmt.Errorf("decode NICo assigned instance state: %w", err)
		}
		if failure != nil {
			event.ManagedHostState = *failure
			statePath = "managed_host_state.instance_state"
		}
	}
	event.ManagedHostState.ComponentMachineID = strings.TrimSpace(event.ManagedHostState.ComponentMachineID)

	switch {
	case event.HostMachineID == "":
		return MachineStateEvent{}, fmt.Errorf("NICo machine-state event: machine_id is required")
	case event.Timestamp.IsZero():
		return MachineStateEvent{}, fmt.Errorf("NICo machine-state event: timestamp is required")
	case event.ManagedHostState.State == "":
		return MachineStateEvent{}, fmt.Errorf("NICo machine-state event: managed_host_state.state is required")
	// NICo includes the component machine ID only in failed states.
	case event.ManagedHostState.State == MachineStateFailed && event.ManagedHostState.ComponentMachineID == "":
		return MachineStateEvent{}, fmt.Errorf("NICo machine-state event: %s.machine_id is required", statePath)
	}

	return event, nil
}

func assignedMachineStateFailure(payload []byte) (*ManagedHostState, error) {
	var envelope struct {
		ManagedHost struct {
			InstanceState json.RawMessage `json:"instance_state"`
		} `json:"managed_host_state"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, err
	}
	instanceState := envelope.ManagedHost.InstanceState
	if len(instanceState) == 0 {
		return nil, nil
	}

	var state struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(instanceState, &state); err != nil {
		return nil, err
	}
	if strings.TrimSpace(state.State) != MachineStateFailed {
		return nil, nil
	}

	var failure ManagedHostState
	if err := json.Unmarshal(instanceState, &failure); err != nil {
		return nil, err
	}
	failure.State = MachineStateFailed
	return &failure, nil
}

// FailureIncidentKey returns the stable deduplication key for a failed component.
func (e MachineStateEvent) FailureIncidentKey() (string, error) {
	if e.ManagedHostState.State != MachineStateFailed {
		return "", fmt.Errorf("machine state %q is not a failure incident", e.ManagedHostState.State)
	}
	hostMachineID := strings.TrimSpace(e.HostMachineID)
	if hostMachineID == "" {
		return "", fmt.Errorf("failed machine-state event: machine_id is required")
	}
	componentMachineID := strings.TrimSpace(e.ManagedHostState.ComponentMachineID)
	if componentMachineID == "" {
		return "", fmt.Errorf("failed machine-state event: managed_host_state.machine_id is required")
	}
	if e.ManagedHostState.Details.FailedAt == nil || e.ManagedHostState.Details.FailedAt.IsZero() {
		return "", fmt.Errorf("failed machine-state event: managed_host_state.details.failed_at is required")
	}

	return strings.Join([]string{
		"nico-machine-state",
		url.PathEscape(hostMachineID),
		url.PathEscape(componentMachineID),
		url.PathEscape(e.ManagedHostState.Details.FailedAt.UTC().Format(time.RFC3339Nano)),
	}, "/"), nil
}
