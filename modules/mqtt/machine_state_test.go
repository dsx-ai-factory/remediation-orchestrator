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
	"strings"
	"testing"
	"time"
)

func TestParseMachineStateEvent(t *testing.T) {
	payload := []byte(`{
		"machine_id": " host-001 ",
		"timestamp": "2026-09-18T16:15:30.123Z",
		"managed_host_state": {
			"state": "failed",
			"machine_id": " dpu-001 ",
			"details": {
				"cause": {"provisioning": {"err": "operation failed"}},
				"failed_at": "2026-09-18T16:14:00Z",
				"source": {"statemachinearea": "mainflow"}
			},
			"retry_count": 2
		}
	}`)

	event, err := ParseMachineStateEvent(payload)
	if err != nil {
		t.Fatalf("ParseMachineStateEvent() error = %v", err)
	}
	if event.HostMachineID != "host-001" {
		t.Errorf("HostMachineID = %q, want %q", event.HostMachineID, "host-001")
	}
	wantTimestamp := time.Date(2026, time.September, 18, 16, 15, 30, 123000000, time.UTC)
	if !event.Timestamp.Equal(wantTimestamp) {
		t.Errorf("Timestamp = %s, want %s", event.Timestamp, wantTimestamp)
	}
	if event.ManagedHostState.State != MachineStateFailed {
		t.Errorf("State = %q, want %q", event.ManagedHostState.State, MachineStateFailed)
	}
	if event.ManagedHostState.ComponentMachineID != "dpu-001" {
		t.Errorf("ComponentMachineID = %q, want %q", event.ManagedHostState.ComponentMachineID, "dpu-001")
	}
	if event.ManagedHostState.Details.FailedAt == nil {
		t.Fatal("FailedAt is nil")
	}
	wantFailedAt := time.Date(2026, time.September, 18, 16, 14, 0, 0, time.UTC)
	if !event.ManagedHostState.Details.FailedAt.Equal(wantFailedAt) {
		t.Errorf("FailedAt = %s, want %s", event.ManagedHostState.Details.FailedAt, wantFailedAt)
	}
	if got, want := string(event.ManagedHostState.Details.Source), `{"statemachinearea": "mainflow"}`; got != want {
		t.Errorf("Source = %s, want %s", got, want)
	}
	if got, want := string(event.ManagedHostState.Details.Cause), `{"provisioning": {"err": "operation failed"}}`; got != want {
		t.Errorf("Cause = %s, want %s", got, want)
	}
	if event.ManagedHostState.RetryCount == nil || *event.ManagedHostState.RetryCount != 2 {
		t.Errorf("RetryCount = %v, want 2", event.ManagedHostState.RetryCount)
	}
}

func TestParseMachineStateEventUnknownState(t *testing.T) {
	event, err := ParseMachineStateEvent([]byte(`{
		"machine_id": "host-001",
		"timestamp": "2026-09-18T16:15:30Z",
		"managed_host_state": {
			"state": "future_state",
			"future_details": {"states": {"dpu-001": "waiting"}}
		}
	}`))
	if err != nil {
		t.Fatalf("ParseMachineStateEvent() error = %v", err)
	}
	if event.ManagedHostState.State != "future_state" {
		t.Errorf("State = %q, want %q", event.ManagedHostState.State, "future_state")
	}
	if _, err := event.FailureIncidentKey(); err == nil {
		t.Fatal("FailureIncidentKey() error = nil, want non-failure error")
	}
}

func TestParseMachineStateEventValidation(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		wantErr string
	}{
		{
			name:    "malformed JSON",
			payload: `{`,
			wantErr: "decode NICo machine-state event",
		},
		{
			name:    "missing host machine ID",
			payload: `{"timestamp":"2026-09-18T16:15:30Z","managed_host_state":{"state":"failed","machine_id":"dpu-001"}}`,
			wantErr: "machine_id is required",
		},
		{
			name:    "missing timestamp",
			payload: `{"machine_id":"host-001","managed_host_state":{"state":"failed","machine_id":"dpu-001"}}`,
			wantErr: "timestamp is required",
		},
		{
			name:    "invalid timestamp",
			payload: `{"machine_id":"host-001","timestamp":"yesterday","managed_host_state":{"state":"failed","machine_id":"dpu-001"}}`,
			wantErr: "decode NICo machine-state event",
		},
		{
			name:    "missing state",
			payload: `{"machine_id":"host-001","timestamp":"2026-09-18T16:15:30Z","managed_host_state":{"machine_id":"dpu-001"}}`,
			wantErr: "managed_host_state.state is required",
		},
		{
			name:    "missing component machine ID",
			payload: `{"machine_id":"host-001","timestamp":"2026-09-18T16:15:30Z","managed_host_state":{"state":"failed"}}`,
			wantErr: "managed_host_state.machine_id is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseMachineStateEvent([]byte(tt.payload))
			if err == nil {
				t.Fatal("ParseMachineStateEvent() error = nil")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseMachineStateEvent() error = %q, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestParseMachineStateEventStringCauseAndSource(t *testing.T) {
	event := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T16:15:30Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"host-001",
			"details":{"cause":"noerror","failed_at":"2026-09-18T16:14:00Z","source":"scout"}
		}
	}`)
	if got := string(event.ManagedHostState.Details.Cause); got != `"noerror"` {
		t.Errorf("Cause = %s, want %q", got, "noerror")
	}
	if _, err := event.FailureIncidentKey(); err != nil {
		t.Errorf("FailureIncidentKey() error = %v", err)
	}
}

func TestFailureIncidentKeyIgnoresPublicationDetails(t *testing.T) {
	first := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T16:15:30Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"dpu-001",
			"details":{"failed_at":"2026-09-18T16:14:00-07:00","cause":{"first":{}}},
			"retry_count":1
		}
	}`)
	second := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T17:15:30Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"dpu-001",
			"details":{"failed_at":"2026-09-18T23:14:00Z","cause":{"second":{}}},
			"retry_count":8
		}
	}`)

	firstKey, err := first.FailureIncidentKey()
	if err != nil {
		t.Fatalf("first FailureIncidentKey() error = %v", err)
	}
	secondKey, err := second.FailureIncidentKey()
	if err != nil {
		t.Fatalf("second FailureIncidentKey() error = %v", err)
	}
	if firstKey != secondKey {
		t.Errorf("equivalent incidents produced different keys: %q != %q", firstKey, secondKey)
	}
	if strings.Contains(firstKey, "16:15:30") || strings.Contains(firstKey, "17:15:30") {
		t.Errorf("incident key %q includes publication timestamp", firstKey)
	}
}

func TestFailureIncidentKeyUsesIncidentIdentity(t *testing.T) {
	base := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T16:15:30Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"dpu-001",
			"details":{"failed_at":"2026-09-18T16:14:00Z"}
		}
	}`)
	baseKey, err := base.FailureIncidentKey()
	if err != nil {
		t.Fatalf("base FailureIncidentKey() error = %v", err)
	}

	variants := []MachineStateEvent{base, base, base}
	variants[0].HostMachineID = "host-002"
	variants[1].ManagedHostState.ComponentMachineID = "dpu-002"
	later := base.ManagedHostState.Details.FailedAt.Add(time.Minute)
	variants[2].ManagedHostState.Details.FailedAt = &later

	for i, event := range variants {
		key, err := event.FailureIncidentKey()
		if err != nil {
			t.Fatalf("variant %d FailureIncidentKey() error = %v", i, err)
		}
		if key == baseKey {
			t.Errorf("variant %d key = %q, want a distinct key", i, key)
		}
	}
}

func TestFailureIncidentKeyRequiresFailedAt(t *testing.T) {
	event := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T16:15:30Z",
		"managed_host_state":{"state":"failed","machine_id":"dpu-001"}
	}`)
	if _, err := event.FailureIncidentKey(); err == nil {
		t.Fatal("FailureIncidentKey() error = nil, want missing failed_at error")
	}
}

func TestFailureIncidentKeyRequiresIdentity(t *testing.T) {
	event := parseTestMachineStateEvent(t, `{
		"machine_id":"host-001",
		"timestamp":"2026-09-18T16:15:30Z",
		"managed_host_state":{
			"state":"failed",
			"machine_id":"dpu-001",
			"details":{"failed_at":"2026-09-18T16:14:00Z"}
		}
	}`)

	event.HostMachineID = " "
	if _, err := event.FailureIncidentKey(); err == nil {
		t.Fatal("FailureIncidentKey() error = nil with missing host machine ID")
	}
	event.HostMachineID = "host-001"
	event.ManagedHostState.ComponentMachineID = " "
	if _, err := event.FailureIncidentKey(); err == nil {
		t.Fatal("FailureIncidentKey() error = nil with missing component machine ID")
	}
}

func TestNICOMachineStateTopic(t *testing.T) {
	if NICOMachineStateTopic != "NICO/v1/machine/+/state" {
		t.Errorf("NICOMachineStateTopic = %q", NICOMachineStateTopic)
	}
}

func parseTestMachineStateEvent(t *testing.T, payload string) MachineStateEvent {
	t.Helper()
	event, err := ParseMachineStateEvent([]byte(payload))
	if err != nil {
		t.Fatalf("ParseMachineStateEvent() error = %v", err)
	}
	return event
}
