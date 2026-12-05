// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package breakfix

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// RepairContext carries the read-only provider observation needed by a workflow.
// Orchestration bookkeeping stays in the shared run store.
type RepairContext struct {
	Fact *knowledge.Fact `json:"observation,omitempty"`
}

func (r *RepairContext) Attrs() scriptrt.StarDict {
	fact := r.Fact
	if fact == nil {
		fact = &knowledge.Fact{}
	}
	properties := make(map[string][]string)
	for _, p := range fact.Properties {
		properties[p.Type] = append(properties[p.Type], p.Value)
	}
	return scriptrt.StarDict{
		"source":      scriptrt.MakeStarValue("Provider publishing the triggering fact.", fact.System),
		"system_key":  scriptrt.MakeStarValue("Key the provider uses when publishing the fact (Fact.SystemKey).", fact.SystemKey),
		"observed_at": scriptrt.MakeStarValue("Fact version timestamp.", fact.ValidFrom),
		"properties":  scriptrt.MakeStarValue("Original fact properties, preserving repeated values.", properties),
	}
}

// MarshalJSON preserves the original observation instead of serializing only
// the script-facing attributes.
func (r *RepairContext) MarshalJSON() ([]byte, error) {
	type plain RepairContext
	return json.Marshal((*plain)(r))
}

// UnmarshalJSON restores the observation when the runtime converts workflow
// arguments back into the registered Starlark type.
func (r *RepairContext) UnmarshalJSON(data []byte) error {
	type plain RepairContext
	return json.Unmarshal(data, (*plain)(r))
}
