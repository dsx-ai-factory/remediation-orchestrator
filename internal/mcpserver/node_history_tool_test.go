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
	"context"
	"encoding/json"
	"testing"
)

func TestNodeHistoryResult_JSONRoundtrip(t *testing.T) {
	r := NodeHistoryResult{
		HostName:     "dgx-a100-001",
		SerialNumber: "S0123456X7890123",
		ClusterID:    "example-dc-cs-001",
		CurrentState: "HEALTHY",
		HistoryWindow: NodeHistoryHistoryWindow{
			FirstSeen:    "2026-01-15T00:00:00Z",
			LastSeen:     "2026-01-22T00:00:00Z",
			LookbackDays: 7,
		},
		Events: []string{"2026-01-20 14:23 - ENTERED_BREAKFIX: GPU_HARDWARE_FAILURE"},
		Summary: NodeHistorySummary{
			TotalBreakfixEntries: 1,
			TimeInBreakfixHours:  2.1,
			IsRecidivist:         false,
		},
		RecentTickets: []NodeHistoryRecentTicket{{ID: "DGX-12345", Status: "CLOSED"}},
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded NodeHistoryResult
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if decoded.HostName != r.HostName || decoded.ClusterID != r.ClusterID || decoded.CurrentState != r.CurrentState {
		t.Errorf("roundtrip: got HostName=%q ClusterID=%q CurrentState=%q", decoded.HostName, decoded.ClusterID, decoded.CurrentState)
	}
	if decoded.Summary.TotalBreakfixEntries != r.Summary.TotalBreakfixEntries || decoded.Summary.IsRecidivist != r.Summary.IsRecidivist {
		t.Errorf("roundtrip summary mismatch")
	}
}

func TestHandleNodeHistory_NilAdapterReturnsError(t *testing.T) {
	handler := handleNodeHistory(nil)
	params := &NodeHistoryParams{Identifier: "dgx-a100-001"}
	_, _, err := handler(context.Background(), nil, params)
	if err == nil {
		t.Fatal("expected ErrNodeHistoryBackendNotConfigured, got nil")
	}
	if err != ErrNodeHistoryBackendNotConfigured {
		t.Errorf("got error %v, want ErrNodeHistoryBackendNotConfigured", err)
	}
}
