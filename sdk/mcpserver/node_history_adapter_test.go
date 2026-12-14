// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
	QueryFunc func(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error)
}

func (m *mockHistoryQueryProvider) Query(ctx context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
	if m.QueryFunc != nil {
		return m.QueryFunc(ctx, filter)
	}
	return 0, nil, nil
}

// mockRecidivistCheckerForNodeHistory implements recidivistChecker for node history adapter tests.
type mockRecidivistCheckerForNodeHistory struct {
	CheckFunc func(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error)
}

func (m *mockRecidivistCheckerForNodeHistory) RecidivistSummary(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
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
	for _, tc := range []struct{ name, sortOrder string }{
		{"history window", "ASC"},
		{"latest event", "DESC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hist := &mockHistoryQueryProvider{
				QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
					if filter.SortOrder == tc.sortOrder {
						return 0, nil, wantErr
					}
					return 0, nil, nil
				},
			}
			adapter := &nodeHistoryAdapterImpl{historyMod: hist}
			_, err := adapter.GetNodeHistory(t.Context(), &NodeHistoryParams{Identifier: "node-01"})
			if !errors.Is(err, wantErr) {
				t.Errorf("GetNodeHistory: got %v, want error wrapping %v", err, wantErr)
			}
		})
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
			if filter.Hostname != "node-01" || filter.ClusterID != "cluster-1" {
				t.Errorf("expected history filtered by host and specified cluster, got %+v", filter)
				return 0, nil, nil
			}
			if filter.SortOrder == "DESC" {
				return 1, records[1:], nil // EXITED_BREAKFIX
			}
			return len(records), records, nil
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
		t.Error("recidivism RecidivistSummary was not called")
	}
	if !result.Summary.IsRecidivist {
		t.Error("IsRecidivist = false, want true")
	}
}

func TestNodeHistoryAdapter_GetNodeHistory_RecidivismError(t *testing.T) {
	hist := &mockHistoryQueryProvider{}
	wantErr := errors.New("recidivism failed")
	asOf := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	recChecker := &mockRecidivistCheckerForNodeHistory{
		CheckFunc: func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
			if window, err := time.ParseDuration(input.TimeWindow); err != nil || window != 48*time.Hour {
				t.Errorf("TimeWindow %q = %v, %v; want 48h", input.TimeWindow, window, err)
			}
			if !input.Now.Equal(asOf) {
				t.Errorf("Now = %s, want as_of_time %s", input.Now, asOf)
			}
			if input.RepeatCount != 0 || input.SameClassCountThreshold >= 0 {
				t.Errorf("thresholds = %d/%d, want the module's", input.RepeatCount, input.SameClassCountThreshold)
			}
			return nil, wantErr
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist, recidivismMod: recChecker}
	_, err := adapter.GetNodeHistory(t.Context(), &NodeHistoryParams{Identifier: "n1", ClusterID: "c1", LookbackDays: new(2), AsOfTime: asOf.Format(time.RFC3339)})
	if !errors.Is(err, wantErr) {
		t.Fatalf("GetNodeHistory error = %v, want %v", err, wantErr)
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
	asOf := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	three := 3
	previousEvent := &history.NodeHistory{
		Hostname:   "n1",
		EventType:  history.ENTERED_BREAKFIX,
		OccurredAt: asOf.AddDate(0, 0, -4),
	}
	hist := &mockHistoryQueryProvider{
		QueryFunc: func(_ context.Context, filter history.QueryConditions) (int, []*history.NodeHistory, error) {
			if !filter.ToTime.Equal(asOf) {
				t.Errorf("%s query ToTime = %s, want %s", filter.SortOrder, filter.ToTime, asOf)
			}
			if filter.SortOrder == "DESC" {
				if !filter.FromTime.IsZero() {
					t.Errorf("latest event query FromTime = %s, want zero", filter.FromTime)
				}
				return 1, []*history.NodeHistory{previousEvent}, nil
			}
			if start := asOf.AddDate(0, 0, -three); !filter.FromTime.Equal(start) {
				t.Errorf("history window query FromTime = %s, want %s", filter.FromTime, start)
			}
			return 0, nil, nil
		},
	}
	adapter := &nodeHistoryAdapterImpl{historyMod: hist}
	result, err := adapter.GetNodeHistory(t.Context(), &NodeHistoryParams{
		Identifier:   "n1",
		LookbackDays: &three,
		AsOfTime:     asOf.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatalf("GetNodeHistory: %v", err)
	}
	if result.HistoryWindow.LookbackDays != 3 {
		t.Errorf("LookbackDays = %d, want 3", result.HistoryWindow.LookbackDays)
	}
	if result.CurrentState != "IN_BREAKFIX" {
		t.Errorf("CurrentState = %q, want IN_BREAKFIX", result.CurrentState)
	}
	if len(result.Events) != 0 {
		t.Errorf("len(Events) = %d, want 0", len(result.Events))
	}
}

func boolPtr(b bool) *bool { return &b }
