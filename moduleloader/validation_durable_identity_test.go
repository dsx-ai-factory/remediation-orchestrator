// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/validation"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestValidationAggregatedResultsDurableIdentity(t *testing.T) {
	module := &validation.Module{}
	scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithModule("validation", scriptrt.ModuleFunc("", nil, module.StarTypes()...)),
	))
	want := &validation.AggregatedResults{
		Id:            "target-001",
		SchemaVersion: "1.0.2",
		Members:       []string{"node-1"},
		Passed:        true,
		Messages:      []string{"sample"},
	}
	// Workflow histories store the type under this name, which is not its import path.
	const stored = `{"type":"*maestro/modules/validation.AggregatedResults","value":{"id":"target-001","schema_version":"1.0.2","members":["node-1"],"passed":true,"messages":["sample"]}}`
	encoded, err := json.Marshal(&scriptrt.DurableValue{Value: want})
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Type != "*maestro/modules/validation.AggregatedResults" {
		t.Fatalf("stored type = %q, want legacy validation identity", envelope.Type)
	}
	payloads := map[string][]byte{"legacy": []byte(stored), "current": encoded}
	for name, payload := range payloads {
		t.Run(name, func(t *testing.T) {
			var decoded scriptrt.DurableValue
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decoded.Value, want) {
				t.Fatalf("decoded = %#v, want %#v", decoded.Value, want)
			}
		})
	}
}
