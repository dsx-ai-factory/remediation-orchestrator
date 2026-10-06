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
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/recidivism"
)

// mockRecidivismBackend is a recidivismBackend for tests. Set CheckRecidivistSyncFunc to control behavior.
type mockRecidivismBackend struct {
	CheckRecidivistSyncFunc func(context.Context, recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error)
}

func (m *mockRecidivismBackend) CheckRecidivistSync(ctx context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
	if m.CheckRecidivistSyncFunc != nil {
		return m.CheckRecidivistSyncFunc(ctx, input)
	}
	return &recidivism.RecidivistStatus{}, nil
}

func TestRecidivismChecker_paramsToInput(t *testing.T) {
	ctx := context.Background()
	var lastInput recidivism.CheckRecidivistInput
	mock := &mockRecidivismBackend{}
	mock.CheckRecidivistSyncFunc = func(_ context.Context, input recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
		lastInput = input
		return &recidivism.RecidivistStatus{}, nil
	}
	checker := &recidivismCheckerImpl{backend: mock}

	// hostname / auto: Hostname set, no stable ID
	_, _ = checker.Check(ctx, &RecidivistCheckParams{
		Identifier:     "node-01",
		IdentifierType: IdentifierTypeHostname,
		ClusterID:      "cluster-a",
		TimeWindow:     "48h",
	})
	if got := lastInput.Hostname; got != "node-01" {
		t.Errorf("Hostname: got %q, want node-01", got)
	}
	if got := lastInput.ClusterID; got != "cluster-a" {
		t.Errorf("ClusterID: got %q, want cluster-a", got)
	}
	if got := lastInput.TimeWindow; got != "48h" {
		t.Errorf("TimeWindow: got %q, want 48h", got)
	}
	if lastInput.StableIDField != "" || lastInput.DatacenterNodeID != "" {
		t.Errorf("hostname should not set StableIDField/DatacenterNodeID: got %q / %q", lastInput.StableIDField, lastInput.DatacenterNodeID)
	}

	// serial: StableIDField and DatacenterNodeID set
	_, _ = checker.Check(ctx, &RecidivistCheckParams{
		Identifier:     "SN12345",
		IdentifierType: IdentifierTypeSerial,
	})
	if got := lastInput.StableIDField; got != stableIDFieldSerial {
		t.Errorf("StableIDField: got %q, want %q", got, stableIDFieldSerial)
	}
	if got := lastInput.DatacenterNodeID; got != "SN12345" {
		t.Errorf("DatacenterNodeID: got %q, want SN12345", got)
	}

	// thresholds
	three := 3
	two := 2
	_, _ = checker.Check(ctx, &RecidivistCheckParams{
		Identifier:             "n1",
		TotalFailureThreshold:  &three,
		RepeatFailureThreshold: &two,
	})
	if got := lastInput.RepeatCount; got != 3 {
		t.Errorf("RepeatCount: got %d, want 3", got)
	}
	if got := lastInput.SameClassCountThreshold; got != 2 {
		t.Errorf("SameClassCountThreshold: got %d, want 2", got)
	}

	// empty identifier_type -> auto (hostname)
	_, _ = checker.Check(ctx, &RecidivistCheckParams{Identifier: "auto-node"})
	if got := lastInput.Hostname; got != "auto-node" {
		t.Errorf("auto Hostname: got %q, want auto-node", got)
	}
}

func TestRecidivismChecker_statusToResult(t *testing.T) {
	ctx := context.Background()
	window := 72 * time.Hour
	status := &recidivism.RecidivistStatus{
		ClusterID:               "c1",
		IsRecidivist:            true,
		RecidivistIDField:       "hostname",
		RecidivistID:            "n1",
		TimeWindowDuration:      window,
		RepeatCountThreshold:    5,
		SameClassCountThreshold: 2,
		RepeatClass:             "imex",
		FailureHistory: []recidivism.RecidivistFailureDetail{
			{Timestamp: "2025-01-01T12:00:00Z", TriageClass: "imex"},
			{Timestamp: "2025-01-02T12:00:00Z", TriageClass: "imex"},
		},
	}
	mock := &mockRecidivismBackend{}
	mock.CheckRecidivistSyncFunc = func(_ context.Context, _ recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
		return status, nil
	}
	checker := &recidivismCheckerImpl{backend: mock}
	result, err := checker.Check(ctx, &RecidivistCheckParams{Identifier: "n1"})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if result.ClusterID != "c1" || !result.IsRecidivist || result.RecidivistID != "n1" {
		t.Errorf("result: ClusterID=%q IsRecidivist=%v RecidivistID=%q", result.ClusterID, result.IsRecidivist, result.RecidivistID)
	}
	if result.TotalFailureThreshold != 5 || result.RepeatFailureThreshold != 2 || result.RepeatClass != "imex" {
		t.Errorf("result: TotalFailureThreshold=%d RepeatFailureThreshold=%d RepeatClass=%q", result.TotalFailureThreshold, result.RepeatFailureThreshold, result.RepeatClass)
	}
	if result.FailureCount != 2 || len(result.FailureHistory) != 2 {
		t.Errorf("result: FailureCount=%d len(FailureHistory)=%d", result.FailureCount, len(result.FailureHistory))
	}
	if result.TimeWindowDuration != "72h0m0s" {
		t.Errorf("TimeWindowDuration: got %q", result.TimeWindowDuration)
	}
}

func TestRecidivismChecker_Check_propagatesError(t *testing.T) {
	ctx := context.Background()
	wantErr := context.DeadlineExceeded
	mock := &mockRecidivismBackend{}
	mock.CheckRecidivistSyncFunc = func(_ context.Context, _ recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
		return nil, wantErr
	}
	checker := &recidivismCheckerImpl{backend: mock}
	_, err := checker.Check(ctx, &RecidivistCheckParams{Identifier: "n1"})
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, wantErr) {
		t.Errorf("got error %v", err)
	}
}

func TestFormatDuration(t *testing.T) {
	// formatDuration is used by statusToResult; test via checker with known duration
	ctx := context.Background()
	mock := &mockRecidivismBackend{}
	mock.CheckRecidivistSyncFunc = func(_ context.Context, _ recidivism.CheckRecidivistInput) (*recidivism.RecidivistStatus, error) {
		return &recidivism.RecidivistStatus{TimeWindowDuration: 24 * time.Hour}, nil
	}
	checker := &recidivismCheckerImpl{backend: mock}
	result, _ := checker.Check(ctx, &RecidivistCheckParams{Identifier: "x"})
	// Go formats 24h as "24h0m0s"
	if result.TimeWindowDuration != "24h0m0s" {
		t.Errorf("TimeWindowDuration: got %q", result.TimeWindowDuration)
	}
}
