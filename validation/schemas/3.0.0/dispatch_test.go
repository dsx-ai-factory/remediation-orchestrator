// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package v3_test

import (
	"encoding/json"
	"reflect"
	"testing"

	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

func TestDispatchInvocationMessageMatchesSchema(t *testing.T) {
	invocation := v3.Invocation{
		InvocationID: "invocation-1",
		TestEntryPoint: v3.TestEntryPoint{
			Reference: "example-test:smoke",
			TestType:  "EXAMPLE",
		},
		Targets: []v3.Target{{
			TargetIdentifiers: []v3.TargetIdentifier{{
				TargetID:     "node-1",
				TargetIDType: v3.TargetIDTypeHostname,
			}},
			TargetType: v3.TargetTypeNode,
		}},
	}
	withOptions := invocation
	withOptions.Targets = []v3.Target{{
		TargetIdentifiers: invocation.Targets[0].TargetIdentifiers,
		TargetType:        v3.TargetTypeNode,
		Firmware: []v3.FirmwareEntry{
			{Component: v3.FirmwareComponentBIOS, Version: "1.4.2"},
			{
				Component:           v3.FirmwareComponentGPUVBIOS,
				Version:             "96.00.89.00.01",
				ComponentIdentifier: &v3.TargetIdentifier{TargetID: "0000:1b:00.0", TargetIDType: v3.TargetIDTypePCIBusID},
			},
		},
	}}
	minimum, maximum := 0.0, 1.0
	// Zero, false and empty-string thresholds are supplied values, not omissions.
	withOptions.Criteria = []v3.Criterion{
		{
			CriterionID: "minimum-throughput",
			MetricName:  "throughput",
			Operation:   v3.OperationGE,
			Limit:       0.0,
			Level:       v3.LevelWarning,
			Source:      "example-policy",
			Version:     "1",
		},
		{CriterionID: "no-errors", MetricName: "has_errors", Operation: v3.OperationEQ, Limit: false},
		{CriterionID: "no-message", MetricName: "message", Operation: v3.OperationEQ, Limit: ""},
		{CriterionID: "range", MetricName: "ratio", Operation: v3.OperationIN, Min: &minimum, Max: &maximum},
	}
	withOptions.FrameworkOptions = json.RawMessage(`{"mode":"smoke"}`)

	tests := []struct {
		name      string
		framework *v3.Framework
		body      v3.TestInvocationBody
	}{
		{
			name: "required fields only",
			body: v3.TestInvocationBody{Invocations: []v3.Invocation{invocation}},
		},
		{
			name:      "optional dispatch fields and criteria",
			framework: &v3.Framework{Name: "example-framework"},
			body: v3.TestInvocationBody{
				Invocations:     []v3.Invocation{invocation, withOptions},
				Capture:         &v3.Capture{OutputSink: "s3://example-results/run-1/", Delivery: "AWAIT"},
				FrameworkConfig: json.RawMessage(`{"scheduler":"example"}`),
			},
		},
	}
	schema := validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			message := v3.TestInvocationMessage{
				SchemaVersion:  v3.SchemaVersion300,
				MessageID:      "message-1",
				CorrelationID:  "correlation-1",
				Framework:      tt.framework,
				Kind:           v3.DispatchKindTestInvocation,
				Sender:         "example/orchestrator",
				SentAt:         "2026-10-19T12:00:00Z",
				TestInvocation: tt.body,
			}
			data, err := json.Marshal(message)
			if err != nil {
				t.Fatalf("encode test invocation: %v", err)
			}
			if err := schema.Validate(data, v3.SchemaVersion300); err != nil {
				t.Fatalf("Go message does not match dispatch schema: %v\nmessage: %s", err, data)
			}
			var decoded v3.TestInvocationMessage
			if err := json.Unmarshal(data, &decoded); err != nil {
				t.Fatalf("decode test invocation: %v", err)
			}
			if !reflect.DeepEqual(decoded, message) {
				t.Errorf("message changed on round trip:\ngot:  %+v\nwant: %+v", decoded, message)
			}
		})
	}
}
