// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import "testing"

func TestUnmarshalJSONObjectToleratesProseAndFences(t *testing.T) {
	resp := "Here is the report you asked for:\n```json\n{\"confidence\":\"low\",\"gaps\":[{\"kind\":\"enrich_output\",\"what\":\"structured nvlink status\"}]}\n```\nThat's all."
	var gr GapReport
	if err := unmarshalJSONObject(resp, &gr); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if gr.Confidence != "low" || len(gr.Gaps) != 1 || gr.Gaps[0].Kind != "enrich_output" {
		t.Fatalf("unexpected parse: %+v", gr)
	}
}

func TestUnmarshalJSONObjectNoObject(t *testing.T) {
	if err := unmarshalJSONObject("no json here", &GapReport{}); err == nil {
		t.Fatal("expected error when no json object present")
	}
}

func TestFilterGapsDropsEmptyWhat(t *testing.T) {
	got := filterGaps([]Gap{
		{Kind: "new_tool", What: "dcgmi wrapper"},
		{Kind: "other", What: "   "},
		{Kind: "bash_command", What: "ibstat parser"},
	})
	if len(got) != 2 {
		t.Fatalf("want 2 kept, got %d: %+v", len(got), got)
	}
}

func TestFilterHandoffStepsRequiresVerifiableStep(t *testing.T) {
	got := filterHandoffSteps([]HandoffStep{
		{Intent: "restart fabric manager", Command: "systemctl restart nvidia-fabricmanager", ExpectedOutput: "all links up"},
		{Intent: "no command", Command: "  ", ExpectedOutput: "x"},
		{Intent: "no expected output", Command: "nvidia-smi", ExpectedOutput: ""},
		{Intent: "", Command: "dmesg", ExpectedOutput: "y"},
	})
	if len(got) != 1 {
		t.Fatalf("want 1 verifiable step, got %d: %+v", len(got), got)
	}
}

func TestMarshalOrNilHandlesTypedNil(t *testing.T) {
	if b := marshalOrNil((*GapReport)(nil)); b != nil {
		t.Fatalf("nil pointer should marshal to nil, got %s", b)
	}
	if b := marshalOrNil(&GapReport{Confidence: "high"}); b == nil {
		t.Fatal("non-nil pointer should marshal to bytes")
	}
}

func TestToStarDataHandlesTypedNil(t *testing.T) {
	if v := toStarData((*HandoffPlan)(nil)); v != nil {
		t.Fatalf("nil pointer should convert to nil, got %v", v)
	}
	v := toStarData(&HandoffPlan{Hypothesis: "h"})
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("want map[string]any, got %T", v)
	}
	if m["hypothesis"] != "h" {
		t.Fatalf("unexpected map: %v", m)
	}
}
