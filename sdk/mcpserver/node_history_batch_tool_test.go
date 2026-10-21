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
	"errors"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHandleNodeHistoryBatch_EmptyIdentifiers(t *testing.T) {
	params := &NodeHistoryBatchParams{Identifiers: nil}
	handler := handleNodeHistoryBatch(nil)
	result, _, err := handler(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("handleNodeHistoryBatch: %v", err)
	}
	var decoded NodeHistoryBatchResult
	textContent, ok := result.Content[0].(*mcp.TextContent)
	if !ok || textContent == nil {
		t.Fatal("expected result.Content[0] to be *mcp.TextContent")
	}
	if err := json.Unmarshal([]byte(textContent.Text), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Results != nil || decoded.Errors != nil {
		t.Errorf("empty params: results=%v errors=%v", decoded.Results, decoded.Errors)
	}
}

func TestHandleNodeHistoryBatch_NilAdapterWithIdentifiersReturnsError(t *testing.T) {
	params := &NodeHistoryBatchParams{Identifiers: []string{"node-001"}}
	handler := handleNodeHistoryBatch(nil)
	_, _, err := handler(context.Background(), nil, params)
	if err == nil {
		t.Fatal("expected ErrNodeHistoryBackendNotConfigured, got nil")
	}
	if err != ErrNodeHistoryBackendNotConfigured {
		t.Errorf("got error %v, want ErrNodeHistoryBackendNotConfigured", err)
	}
}

// mockNodeHistoryAdapter returns success for identifiers that are not "unknown-node"; "unknown-node" returns an error (for partial-success test).
type mockNodeHistoryAdapter struct{}

func (mockNodeHistoryAdapter) GetNodeHistory(ctx context.Context, params *NodeHistoryParams) (NodeHistoryResult, error) {
	if params.Identifier == "unknown-node" {
		return NodeHistoryResult{}, errors.New("not found")
	}
	return NodeHistoryResult{
		HostName:      params.Identifier,
		ClusterID:     "default",
		CurrentState:  "HEALTHY",
		HistoryWindow: NodeHistoryHistoryWindow{LookbackDays: 7},
		Summary:       NodeHistorySummary{},
	}, nil
}

func TestHandleNodeHistoryBatch_PartialSuccess(t *testing.T) {
	params := &NodeHistoryBatchParams{
		Identifiers:  []string{"dgx-a100-001", "unknown-node", "node-002"},
		LookbackDays: intPtr(7),
	}
	handler := handleNodeHistoryBatch(mockNodeHistoryAdapter{})
	result, _, err := handler(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("handleNodeHistoryBatch: %v", err)
	}
	textContent, ok := result.Content[0].(*mcp.TextContent)
	if !ok || textContent == nil {
		t.Fatal("expected result.Content[0] to be *mcp.TextContent")
	}
	var decoded NodeHistoryBatchResult
	if err := json.Unmarshal([]byte(textContent.Text), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Results) != 2 {
		t.Fatalf("len(results) = %d, want 2", len(decoded.Results))
	}
	if len(decoded.Errors) != 1 {
		t.Fatalf("len(errors) = %d, want 1", len(decoded.Errors))
	}
	if decoded.Errors[0].Identifier != "unknown-node" || decoded.Errors[0].Error != "not found" {
		t.Errorf("errors[0] = %+v", decoded.Errors[0])
	}
	if decoded.Results[0].Identifier != "dgx-a100-001" || decoded.Results[1].Identifier != "node-002" {
		t.Errorf("results identifiers: %q, %q", decoded.Results[0].Identifier, decoded.Results[1].Identifier)
	}
	if decoded.Results[0].Data.HostName != "dgx-a100-001" {
		t.Errorf("results[0].data.host_name = %q", decoded.Results[0].Data.HostName)
	}
}

func intPtr(n int) *int { return &n }

func TestNodeHistoryBatchResult_JSONRoundtrip(t *testing.T) {
	want := NodeHistoryBatchResult{
		Results: []NodeHistoryBatchResultItem{
			{Identifier: "node-1", IdentifierType: "hostname", Data: NodeHistoryResult{HostName: "node-1", ClusterID: "c1", CurrentState: "HEALTHY"}},
		},
		Errors: []NodeHistoryBatchErrorItem{{Identifier: "unknown-node", Error: "not found"}},
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded NodeHistoryBatchResult
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(decoded.Results) != 1 || len(decoded.Errors) != 1 {
		t.Fatalf("roundtrip len: results=%d errors=%d", len(decoded.Results), len(decoded.Errors))
	}
	if decoded.Results[0].Identifier != want.Results[0].Identifier || decoded.Errors[0].Error != want.Errors[0].Error {
		t.Errorf("roundtrip content mismatch")
	}
}
