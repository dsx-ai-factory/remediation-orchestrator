// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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

// ParseMachineStateEvent decodes and validates a version 1 NICo machine-state event.
func ParseMachineStateEvent(payload []byte) (MachineStateEvent, error) {
	var event MachineStateEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		return MachineStateEvent{}, fmt.Errorf("decode NICo machine-state event: %w", err)
	}

	event.HostMachineID = strings.TrimSpace(event.HostMachineID)
	event.ManagedHostState.State = strings.TrimSpace(event.ManagedHostState.State)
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
		return MachineStateEvent{}, fmt.Errorf("NICo machine-state event: managed_host_state.machine_id is required")
	}

	return event, nil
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
