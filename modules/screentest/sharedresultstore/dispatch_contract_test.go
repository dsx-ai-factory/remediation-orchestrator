// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sharedresultstore

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

const dispatchTestRunID = "99999999-9999-4999-8999-999999999999"

func validDispatchContractInput() DispatchContractInput {
	return DispatchContractInput{
		CorrelationID:  "example-framework:cluster-a:screen-test-snst-1700000000",
		RunID:          dispatchTestRunID,
		LaunchSequence: 1,
		SentAt:         time.Date(2026, time.October, 16, 12, 34, 56, 123000000, time.FixedZone("PDT", -7*60*60)),
		SuiteName:      "snst",
		Sender:         "maestro/touchless",
		Nodes: []DispatchNode{
			{Hostname: "node-b", DatacenterNodeID: "registry-b"},
			{Hostname: "node-a", DatacenterNodeID: "registry-a"},
		},
		Invocations: []DispatchInvocation{
			{TestEntryPoint: v3.TestEntryPoint{Reference: "snst-nvssvt:smoke", TestType: "SNST"}},
			{
				TestEntryPoint: v3.TestEntryPoint{Reference: "fast-nccl:single_node", TestType: "SNST"},
				Criteria: []v3.Criterion{{
					CriterionID: "busbw-floor",
					MetricName:  "busbw",
					Operation:   v3.OperationGE,
					Limit:       600.0,
				}},
			},
		},
	}
}

func TestBuildDispatchContractProducesStableMessage(t *testing.T) {
	t.Parallel()
	input := validDispatchContractInput()
	originalNodes := slices.Clone(input.Nodes)
	got, err := BuildDispatchContract(input)
	if err != nil {
		t.Fatalf("BuildDispatchContract: %v", err)
	}
	schema := validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())
	if schemaErr := schema.Validate([]byte(got), v3.SchemaVersion300); schemaErr != nil {
		t.Fatalf("built contract does not match dispatch schema: %v\ncontract: %s", schemaErr, got)
	}
	if !reflect.DeepEqual(input.Nodes, originalNodes) {
		t.Error("building dispatch targets changed the caller's node order")
	}

	// Target order is not contract meaning, so node discovery order must not
	// change the message identity or bytes a replay sends.
	reordered := input
	reordered.Nodes = slices.Clone(input.Nodes)
	slices.Reverse(reordered.Nodes)
	again, err := BuildDispatchContract(reordered)
	if err != nil {
		t.Fatalf("BuildDispatchContract with reordered nodes: %v", err)
	}
	if got != again {
		t.Errorf("reordered node discovery changed the contract:\nfirst:  %s\nsecond: %s", got, again)
	}

	const want = `{"schema_version":"3.0.0","message_id":"7a15ffdf-3526-5a6f-992a-1f27eccac88e","correlation_id":"example-framework:cluster-a:screen-test-snst-1700000000","kind":"TEST_INVOCATION","sender":"maestro/touchless","sent_at":"2026-10-16T19:34:56.123Z","test_invocation":{"invocations":[{"invocation_id":"d902cd8e-9adb-53d0-87f0-15e6229e4380","test_entry_point":{"reference":"snst-nvssvt:smoke","test_type":"SNST"},"targets":[{"target_identifiers":[{"target_id":"node-a","target_id_type":"HOSTNAME"},{"target_id":"registry-a","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"},{"target_identifiers":[{"target_id":"node-b","target_id_type":"HOSTNAME"},{"target_id":"registry-b","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"}]},{"invocation_id":"218da6b5-5da3-5a62-b953-73cbaf30eb2c","test_entry_point":{"reference":"fast-nccl:single_node","test_type":"SNST"},"targets":[{"target_identifiers":[{"target_id":"node-a","target_id_type":"HOSTNAME"},{"target_id":"registry-a","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"},{"target_identifiers":[{"target_id":"node-b","target_id_type":"HOSTNAME"},{"target_id":"registry-b","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"}],"criteria":[{"criterion_id":"busbw-floor","metric_name":"busbw","operation":"GE","limit":600}]}]}}`
	if got != want {
		t.Errorf("contract = %s", got)
	}

	input.FrameworkName = "sample-framework"
	named, err := BuildDispatchContract(input)
	if err != nil {
		t.Fatalf("build contract with framework: %v", err)
	}
	if err := schema.Validate([]byte(named), v3.SchemaVersion300); err != nil {
		t.Fatalf("dispatch with framework does not match schema: %v", err)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(named), &message); err != nil {
		t.Fatalf("decode dispatch with framework: %v", err)
	}
	if message.Framework == nil || *message.Framework != (v3.Framework{Name: "sample-framework"}) {
		t.Errorf("dispatch framework = %+v, want the configured framework name without a version", message.Framework)
	}
}

func TestBuildDispatchContractCarriesNodeFirmware(t *testing.T) {
	t.Parallel()
	input := validDispatchContractInput()
	firmware := []v3.FirmwareEntry{
		{Component: v3.FirmwareComponentBIOS, Version: "1.4.2"},
		{
			Component:           v3.FirmwareComponentGPUVBIOS,
			Version:             "96.00.89.00.01",
			ComponentIdentifier: &v3.TargetIdentifier{TargetID: "0000:1b:00.0", TargetIDType: v3.TargetIDTypePCIBusID},
		},
	}
	target := DispatchTargets(input.Nodes)[0]
	input.Metadata = &v3.Metadata{Snapshots: []v3.MetadataSnapshot{
		{
			CollectedAt: "2026-09-04T07:00:00-07:00",
			Collector:   &v3.MetadataCollector{Name: "redfish-inventory", Description: "Read the management controller inventory."},
			Targets:     []v3.TargetMetadata{{Target: target, Firmware: firmware}},
		},
		{CollectedAt: "2026-09-04T07:10:00Z", Execution: &v3.ExecutionMetadata{Software: []v3.SoftwareEntry{{Name: "runner", Version: "1"}}}, Targets: []v3.TargetMetadata{{Target: target, Firmware: []v3.FirmwareEntry{{Component: v3.FirmwareComponentBIOS, Version: "2"}}}}},
	}}
	contract, err := BuildDispatchContract(input)
	if err != nil {
		t.Fatalf("BuildDispatchContract: %v", err)
	}
	schema := validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())
	if schemaErr := schema.Validate([]byte(contract), v3.SchemaVersion300); schemaErr != nil {
		t.Fatalf("built contract does not match dispatch schema: %v\ncontract: %s", schemaErr, contract)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode contract: %v", err)
	}
	if !reflect.DeepEqual(message.Metadata, input.Metadata) {
		t.Errorf("metadata = %+v, want %+v", message.Metadata, input.Metadata)
	}
}

func TestBuildDispatchContractGivesRepeatedTestsDistinctInvocationIDs(t *testing.T) {
	t.Parallel()
	input := validDispatchContractInput()
	input.Invocations = []DispatchInvocation{input.Invocations[0], input.Invocations[0]}
	contract, err := BuildDispatchContract(input)
	if err != nil {
		t.Fatalf("BuildDispatchContract: %v", err)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode contract: %v", err)
	}
	invocations := message.TestInvocation.Invocations
	if len(invocations) != 2 {
		t.Fatalf("invocations = %d, want 2", len(invocations))
	}
	if message.CorrelationID != input.CorrelationID {
		t.Errorf("correlation_id = %q, want the launcher's %q", message.CorrelationID, input.CorrelationID)
	}
	ids := []string{message.MessageID}
	for _, invocation := range invocations {
		ids = append(ids, invocation.InvocationID)
	}
	seen := map[string]bool{message.CorrelationID: true}
	for _, value := range ids {
		id, err := uuid.Parse(value)
		if err != nil || id.Version() != 5 {
			t.Errorf("id %q is not UUIDv5: %v", value, err)
		}
		if seen[value] {
			t.Errorf("dispatch reuses id %q across purposes or repeated tests", value)
		}
		seen[value] = true
	}
}

func TestBuildDispatchContractRejectsInvalidFirmware(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry v3.FirmwareEntry
		field string
	}{
		{"blank version", v3.FirmwareEntry{Component: v3.FirmwareComponentBIOS, Version: " "}, "version"},
		{"missing component identifier", v3.FirmwareEntry{Component: v3.FirmwareComponentGPUVBIOS, Version: "1"}, "component_identifier"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := validDispatchContractInput()
			observation := v3.TargetMetadata{Target: DispatchTargets(input.Nodes)[0], Firmware: []v3.FirmwareEntry{tc.entry}}
			input.Metadata = &v3.Metadata{Snapshots: []v3.MetadataSnapshot{{CollectedAt: "2026-09-04T07:00:00Z", Targets: []v3.TargetMetadata{observation}}}}
			got, err := BuildDispatchContract(input)
			if got != "" || err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("contract = %q, error = %v; want empty contract and error naming %s", got, err, tc.field)
			}
		})
	}
}

func TestBuildDispatchContractRefusesIncompleteInputs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*DispatchContractInput)
		want   string
	}{
		{"run identity", func(in *DispatchContractInput) { in.RunID = "" }, "build dispatch ids"},
		{"missing correlation", func(in *DispatchContractInput) { in.CorrelationID = "" }, "correlation_id"},
		{"oversize correlation", func(in *DispatchContractInput) { in.CorrelationID = strings.Repeat("a", MaxDocumentIDBytes+1) }, "correlation_id"},
		{"send time", func(in *DispatchContractInput) { in.SentAt = time.Time{} }, "send time"},
		{"sender", func(in *DispatchContractInput) { in.Sender = " " }, "no sender"},
		{"invocations", func(in *DispatchContractInput) { in.Invocations = nil }, "invocations"},
		{"targets", func(in *DispatchContractInput) { in.Nodes = nil }, "target nodes"},
		{"hostname", func(in *DispatchContractInput) { in.Nodes[0].Hostname = "" }, "hostname"},
		{"blank hostname", func(in *DispatchContractInput) { in.Nodes[0].Hostname = " \t" }, "hostname"},
		{"node id", func(in *DispatchContractInput) { in.Nodes[0].DatacenterNodeID = "" }, "durable node id"},
		{"blank node id", func(in *DispatchContractInput) { in.Nodes[0].DatacenterNodeID = " \t" }, "durable node id"},
		{"duplicate target", func(in *DispatchContractInput) { in.Nodes = append(in.Nodes, in.Nodes[0]) }, "appears twice"},
		{"invalid collection time", func(in *DispatchContractInput) {
			in.Metadata = &v3.Metadata{Snapshots: []v3.MetadataSnapshot{
				{CollectedAt: "2026-09-04T07:00:00Z"},
				{CollectedAt: "yesterday"},
			}}
		}, "metadata snapshot 1 collected_at"},
		{"duplicate firmware", func(in *DispatchContractInput) {
			in.Metadata = &v3.Metadata{Snapshots: []v3.MetadataSnapshot{{CollectedAt: "2026-09-04T07:00:00Z", Targets: []v3.TargetMetadata{{Target: DispatchTargets(in.Nodes)[0], Firmware: []v3.FirmwareEntry{
				{Component: v3.FirmwareComponentBIOS, Version: "1"},
				{Component: v3.FirmwareComponentBIOS, Version: "2"},
			}}}}}}
		}, "firmware BIOS appears twice"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			input := validDispatchContractInput()
			tt.mutate(&input)
			_, err := BuildDispatchContract(input)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestDispatchLaunchNamespaceIdentity(t *testing.T) {
	t.Parallel()
	first, err := dispatchLaunchNamespace(dispatchTestRunID, 1)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		runID    string
		sequence uint64
		wantSame bool
	}{
		{"same launch", dispatchTestRunID, 1, true},
		{"later launch in same run", dispatchTestRunID, 2, false},
		{"another workflow run", "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 1, false},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := dispatchLaunchNamespace(tt.runID, tt.sequence)
			if err != nil {
				t.Fatal(err)
			}
			if (got == first) != tt.wantSame {
				t.Errorf("namespace = %s, first = %s, want same = %t", got, first, tt.wantSame)
			}
			if got.Version() != 5 {
				t.Errorf("namespace %s is not UUIDv5", got)
			}
		})
	}
}

func TestDispatchLaunchNamespaceRejectsMissingIdentity(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		runID    string
		sequence uint64
		want     string
	}{
		{"missing run", "", 1, "workflow run UUID"},
		{"invalid run", "not-a-uuid", 1, "workflow run UUID"},
		{"zero run", uuid.Nil.String(), 1, "workflow run UUID"},
		{"missing sequence", dispatchTestRunID, 0, "launch sequence"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := dispatchLaunchNamespace(tt.runID, tt.sequence)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("dispatchLaunchNamespace error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestBuildDispatchContractNamesTheGivenSender(t *testing.T) {
	t.Parallel()
	input := validDispatchContractInput()
	input.Sender = "example/sender"
	contract, err := BuildDispatchContract(input)
	if err != nil {
		t.Fatalf("BuildDispatchContract: %v", err)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode contract: %v", err)
	}
	if message.Sender != input.Sender {
		t.Errorf("sender = %q, want the caller's %q", message.Sender, input.Sender)
	}
}
