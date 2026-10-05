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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mockRecidivismChecker is a RecidivismChecker for tests. Set CheckFunc to control behavior.
type mockRecidivismChecker struct {
	CheckFunc func(context.Context, *RecidivistCheckParams) (RecidivistCheckResult, error)
}

func (m *mockRecidivismChecker) Check(ctx context.Context, params *RecidivistCheckParams) (RecidivistCheckResult, error) {
	if m.CheckFunc != nil {
		return m.CheckFunc(ctx, params)
	}
	return RecidivistCheckResult{}, nil
}

func TestHandleRecidivistCheckBatch_EmptyIdentifiers(t *testing.T) {
	params := &RecidivistCheckBatchParams{Identifiers: nil}
	handler := handleRecidivistCheckBatch(nil)
	result, _, err := handler(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("handleRecidivistCheckBatch: %v", err)
	}
	var decoded RecidivistCheckBatchResult
	textContent, ok := result.Content[0].(*mcp.TextContent)
	if !ok || textContent == nil {
		t.Fatal("expected result.Content[0] to be *mcp.TextContent")
	}
	if err := json.Unmarshal([]byte(textContent.Text), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Results == nil {
		t.Error("results should be non-nil map")
	}
	if len(decoded.Results) != 0 {
		t.Errorf("len(results) = %d, want 0", len(decoded.Results))
	}
}

func TestHandleRecidivistCheckBatch_NilCheckerReturnsError(t *testing.T) {
	params := &RecidivistCheckBatchParams{Identifiers: []string{"node-01"}}
	handler := handleRecidivistCheckBatch(nil)
	_, _, err := handler(context.Background(), nil, params)
	if err == nil {
		t.Fatal("expected ErrRecidivistBackendNotConfigured, got nil")
	}
	if err != ErrRecidivistBackendNotConfigured {
		t.Errorf("got error %v, want ErrRecidivistBackendNotConfigured", err)
	}
}

func TestHandleRecidivistCheckBatch_MockResultPerId(t *testing.T) {
	params := &RecidivistCheckBatchParams{
		Identifiers:    []string{"node-01", "hostname", "ab"},
		ClusterID:      "my-cluster",
		TimeWindow:     "72h",
		IdentifierType: "auto",
	}
	mock := &mockRecidivismChecker{}
	mock.CheckFunc = func(_ context.Context, p *RecidivistCheckParams) (RecidivistCheckResult, error) {
		clusterID := p.ClusterID
		if clusterID == "" {
			clusterID = "default"
		}
		tw := p.TimeWindow
		if tw == "" {
			tw = "72h"
		}
		return RecidivistCheckResult{
			ClusterID:          clusterID,
			RecidivistID:       p.Identifier,
			TimeWindowDuration: tw,
			IsRecidivist:       len(p.Identifier)%2 == 1,
		}, nil
	}
	handler := handleRecidivistCheckBatch(mock)
	result, _, err := handler(context.Background(), nil, params)
	if err != nil {
		t.Fatalf("handleRecidivistCheckBatch: %v", err)
	}
	textContent, ok := result.Content[0].(*mcp.TextContent)
	if !ok || textContent == nil {
		t.Fatal("expected result.Content[0] to be *mcp.TextContent")
	}
	text := textContent.Text
	var decoded RecidivistCheckBatchResult
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded.Results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(decoded.Results))
	}
	// Mock: is_recidivist when len(identifier) is odd. node-01 len=7 odd->true, hostname len=8 even->false, ab len=2 even->false
	for id, wantRecidivist := range map[string]bool{"node-01": true, "hostname": false, "ab": false} {
		r, ok := decoded.Results[id]
		if !ok {
			t.Errorf("missing result for %q", id)
			continue
		}
		if r.IsRecidivist != wantRecidivist {
			t.Errorf("identifier %q: is_recidivist = %v, want %v", id, r.IsRecidivist, wantRecidivist)
		}
		if r.ClusterID != "my-cluster" || r.TimeWindowDuration != "72h" {
			t.Errorf("identifier %q: cluster_id or time_window wrong", id)
		}
	}
}

func TestRecidivistCheckBatchResult_JSONRoundtrip(t *testing.T) {
	want := RecidivistCheckBatchResult{
		Results: map[string]RecidivistCheckResult{
			"node-1": {IsRecidivist: true, ClusterID: "c1", RecidivistID: "node-1"},
			"node-2": {IsRecidivist: false, ClusterID: "c1", RecidivistID: "node-2"},
		},
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var decoded RecidivistCheckBatchResult
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(decoded.Results) != 2 {
		t.Fatalf("roundtrip len(results) = %d, want 2", len(decoded.Results))
	}
	if decoded.Results["node-1"].IsRecidivist != true || decoded.Results["node-2"].IsRecidivist != false {
		t.Errorf("roundtrip is_recidivist mismatch")
	}
}
