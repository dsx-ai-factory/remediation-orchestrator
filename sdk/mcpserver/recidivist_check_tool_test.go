// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcpserver

import (
	"encoding/json"
	"testing"
)

func TestRecidivistCheckResult(t *testing.T) {
	tests := []struct {
		identifier string
		recidivist bool
	}{
		{"", false},
		{"a", true},
		{"ab", false},
		{"hostname", false},
		{"node-01", true},
	}
	for _, tt := range tests {
		out := RecidivistCheckResult{
			IsRecidivist:       tt.recidivist,
			ClusterID:          "default",
			FailureCount:       0,
			RecidivistID:       tt.identifier,
			TimeWindowDuration: "72h",
		}
		b, err := json.Marshal(out)
		if err != nil {
			t.Errorf("Marshal: %v", err)
			continue
		}
		var decoded RecidivistCheckResult
		if err := json.Unmarshal(b, &decoded); err != nil {
			t.Errorf("Unmarshal: %v", err)
		}
		if decoded.RecidivistID != tt.identifier || decoded.IsRecidivist != tt.recidivist {
			t.Errorf("roundtrip: got RecidivistID=%q IsRecidivist=%v", decoded.RecidivistID, decoded.IsRecidivist)
		}
	}
}

func TestRecidivistCheckResult_FullResponse(t *testing.T) {
	// Full response shape matches is_recidivist return type
	r := RecidivistCheckResult{
		ClusterID:             "my-cluster",
		FailureCount:          3,
		IsRecidivist:          true,
		RecidivistIDField:     "serial",
		RecidivistID:          "S0123456X7890123",
		TimeWindowDuration:    "72h",
		TotalFailureThreshold: 3,
		FailureHistory: []FailureHistoryEntry{
			{Timestamp: "2026-01-18T08:00:00Z", TriageClass: "imex"},
			{Timestamp: "2026-01-19T14:30:00Z", TriageClass: "imex"},
		},
		RepeatFailureThreshold: 2,
		RepeatClass:            "imex",
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded RecidivistCheckResult
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.ClusterID != r.ClusterID || decoded.FailureCount != r.FailureCount ||
		decoded.IsRecidivist != r.IsRecidivist || decoded.RecidivistIDField != r.RecidivistIDField ||
		decoded.RecidivistID != r.RecidivistID || len(decoded.FailureHistory) != len(r.FailureHistory) ||
		decoded.RepeatClass != r.RepeatClass ||
		decoded.TotalFailureThreshold != r.TotalFailureThreshold ||
		decoded.RepeatFailureThreshold != r.RepeatFailureThreshold {
		t.Errorf("roundtrip full response: got %+v", decoded)
	}
}
