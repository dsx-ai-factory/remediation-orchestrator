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
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
)

// mockHistoryQueryProvider implements historyQueryProvider for tests.
type mockHistoryQueryProvider struct {
	QueryFunc     func(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error)
	LastEventFunc func(ctx context.Context, clusterID, hostname string, excludeEventTypes []string, includeEventTypes []string, tags map[string]string) (*history.NodeHistory, error)
}

func (m *mockHistoryQueryProvider) Query(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
	if m.QueryFunc != nil {
		return m.QueryFunc(ctx, filter)
	}
	return 0, nil, nil
}

func (m *mockHistoryQueryProvider) LastEvent(ctx context.Context, clusterID, hostname string, excludeEventTypes []string, includeEventTypes []string, tags map[string]string) (*history.NodeHistory, error) {
	if m.LastEventFunc != nil {
		return m.LastEventFunc(ctx, clusterID, hostname, excludeEventTypes, includeEventTypes, tags)
	}
	return nil, nil
}

// mockRecidivistCheckerForNodeHistory implements recidivistChecker for node history adapter tests.
type mockRecidivistCheckerForNodeHistory struct {
	CheckFunc func(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error)
}

func (m *mockRecidivistCheckerForNodeHistory) CheckRecidivistSync(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
	if m.CheckFunc != nil {
		return m.CheckFunc(ctx, input)
	}
	return &recidivism.RecidivistStatus{}, nil
}

func TestNewNodeHistoryAdapter(t *testing.T) {
	if got := NewNodeHistoryAdapter(nil, nil); got != nil {
		t.Errorf("NewNodeHistoryAdapter(nil, nil) = %v, want nil", got)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_QueryError(t *testing.T) {
	wantErr := errors.New("query failed")
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 0, nil, wantErr
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{Identifier: "node-01"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("GetNodeHistory: got %v, want error wrapping %v", err, wantErr)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SerialNotFound(t *testing.T) {
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			// resolveHostnameBySerial uses Tags serial_number
			if len(filter.Tags) > 0 && filter.Tags["serial_number"] == "SN-UNKNOWN" {
				return 0, nil, nil // no records = serial not found
			}
			return 0, nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	_, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:     "SN-UNKNOWN",
		IdentifierType: IdentifierTypeSerial,
	})
	if err == nil {
		t.Fatal("expected error for unknown serial, got nil")
	}
	if want := "no history found for serial"; !strings.Contains(err.Error(), want) {
		t.Errorf("GetNodeHistory: got %v, want error containing %q", err, want)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SuccessHostname(t *testing.T) {
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	records := []*history.NodeHistory{
		{
			ID:         1,
			OccurredAt: base,
			Hostname:   "node-01",
			ClusterID:  "cluster-1",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"triage_class": "gpu", "reason": "gpu_temp"},
		},
		{
			ID:         2,
			OccurredAt: base.Add(1 * time.Hour),
			Hostname:   "node-01",
			ClusterID:  "cluster-1",
			EventType:  history.EXITED_BREAKFIX,
			Tags:       map[string]string{},
		},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			if filter.Hostname == "node-01" && filter.Tags == nil {
				return len(records), records, nil
			}
			return 0, nil, nil
		},
		LastEventFunc: func(_ context.Context, clusterID, hostname string, _ []string, _ []string, _ map[string]string) (*history.NodeHistory, error) {
			if hostname == "node-01" {
				return records[1], nil // EXITED_BREAKFIX
			}
			return nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "node-01",
		ClusterID:  "cluster-1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HostName != "node-01" {
		t.Errorf("HostName = %q, want node-01", result.HostName)
	}
	if result.ClusterID != "cluster-1" {
		t.Errorf("ClusterID = %q, want cluster-1", result.ClusterID)
	}
	if result.CurrentState != "HEALTHY" {
		t.Errorf("CurrentState = %q, want HEALTHY", result.CurrentState)
	}
	if len(result.Events) != 2 {
		t.Errorf("len(Events) = %d, want 2", len(result.Events))
	}
	if result.Summary.TotalBreakfixEntries != 1 {
		t.Errorf("TotalBreakfixEntries = %d, want 1", result.Summary.TotalBreakfixEntries)
	}
	if result.Summary.TimeInBreakfixHours <= 0 {
		t.Errorf("TimeInBreakfixHours = %v, want > 0", result.Summary.TimeInBreakfixHours)
	}
	if result.Summary.IsRecidivist {
		t.Error("IsRecidivist = true, want false (no recidivism module)")
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_SerialResolved(t *testing.T) {
	// First Query (by serial_number tag) returns one record with hostname; second Query (by hostname) returns records.
	hostnameRecords := []*history.NodeHistory{
		{
			ID:         1,
			OccurredAt: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC),
			Hostname:   "resolved-host",
			ClusterID:  "c1",
			EventType:  history.ENTERED_BREAKFIX,
			Tags:       map[string]string{"serial_number": "SN123"},
		},
	}
	queryCount := 0
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			queryCount++
			if filter.Tags != nil && filter.Tags["serial_number"] == "SN123" {
				return 1, []*history.NodeHistory{{Hostname: "resolved-host", ClusterID: "c1"}}, nil
			}
			if filter.Hostname == "resolved-host" {
				return 1, hostnameRecords, nil
			}
			return 0, nil, nil
		},
		LastEventFunc: func(_ context.Context, _, hostname string, _ []string, _ []string, _ map[string]string) (*history.NodeHistory, error) {
			if hostname == "resolved-host" {
				return hostnameRecords[0], nil
			}
			return nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:     "SN123",
		IdentifierType: IdentifierTypeSerial,
		ClusterID:      "c1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HostName != "resolved-host" {
		t.Errorf("HostName = %q, want resolved-host", result.HostName)
	}
	if result.SerialNumber != "SN123" {
		t.Errorf("SerialNumber = %q, want SN123", result.SerialNumber)
	}
	if queryCount < 2 {
		t.Errorf("expected at least 2 Query calls (serial resolve + main), got %d", queryCount)
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_IsRecidivistFromModule(t *testing.T) {
	records := []*history.NodeHistory{
		{Hostname: "n1", ClusterID: "c1", EventType: history.ENTERED_BREAKFIX, OccurredAt: time.Now().Add(-1 * time.Hour), Tags: map[string]string{}},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 1, records, nil
		},
		LastEventFunc: func(_ context.Context, _, _ string, _ []string, _ []string, _ map[string]string) (*history.NodeHistory, error) {
			return records[0], nil
		},
	}
	recidivismCalled := false
	recChecker := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			recidivismCalled = true
			if input.ClusterID != "c1" || input.Hostname != "n1" {
				return &recidivism.RecidivistStatus{IsRecidivist: false}, nil
			}
			return &recidivism.RecidivistStatus{IsRecidivist: true}, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: recChecker}
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "n1",
		ClusterID:  "c1",
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if !recidivismCalled {
		t.Error("recidivism CheckRecidivistSync was not called")
	}
	if !result.Summary.IsRecidivist {
		t.Error("IsRecidivist = false, want true")
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_IncludeFlags(t *testing.T) {
	records := []*history.NodeHistory{
		{
			Hostname: "n1", ClusterID: "c1", EventType: history.ENTERED_BREAKFIX,
			OccurredAt: time.Now(), Tags: map[string]string{"ticket": "T-1", "status": "OPEN"},
		},
		{
			Hostname: "n1", ClusterID: "c1", EventType: history.DIAGNOSED,
			OccurredAt: time.Now(), Tags: map[string]string{"component": "gpu", "reason": "failed"},
		},
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, _ history.QueryConditions) (int, []*history.NodeHistory, error) {
			return len(records), records, nil
		},
		LastEventFunc: func(_ context.Context, _, _ string, _ []string, _ []string, _ map[string]string) (*history.NodeHistory, error) {
			return records[0], nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}

	// include_* = false or unset: omit tickets, diagnostics, failure_details
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier: "n1", ClusterID: "c1", IncludeTickets: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if len(result.RecentTickets) != 0 {
		t.Errorf("IncludeTickets=false: got %d recent_tickets, want 0", len(result.RecentTickets))
	}

	// include_* = true: return tickets, diagnostics, failure_details
	result, err = adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:            "n1",
		ClusterID:             "c1",
		IncludeTickets:        boolPtr(true),
		IncludeDiagnostics:    boolPtr(true),
		IncludeFailureDetails: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if len(result.RecentTickets) != 1 || result.RecentTickets[0].ID != "T-1" {
		t.Errorf("IncludeTickets=true: got recent_tickets %v, want [{ID: T-1}]", result.RecentTickets)
	}
	if len(result.Diagnostics) != 1 || result.Diagnostics[0].Type != "gpu" {
		t.Errorf("IncludeDiagnostics=true: got %v", result.Diagnostics)
	}
	if len(result.FailureDetails) != 1 {
		t.Errorf("IncludeFailureDetails=true: got %d, want 1", len(result.FailureDetails))
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_LookbackDays(t *testing.T) {
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			return 0, nil, nil
		},
		LastEventFunc: func(_ context.Context, _, _ string, _ []string, _ []string, _ map[string]string) (*history.NodeHistory, error) {
			return nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: nil}
	three := 3
	result, err := adapter.GetNodeHistory(context.Background(), &NodeHistoryParams{
		Identifier:   "n1",
		LookbackDays: &three,
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HistoryWindow.LookbackDays != 3 {
		t.Errorf("LookbackDays = %d, want 3", result.HistoryWindow.LookbackDays)
	}
}

func boolPtr(b bool) *bool { return &b }
