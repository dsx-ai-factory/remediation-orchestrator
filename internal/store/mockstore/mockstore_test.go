// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mockstore_test

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
)

func TestMockStore_SetFeatureFlagWithUser_Changed_FirstInsert(t *testing.T) {
	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	ctx := t.Context()

	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_first_insert", true, "user-a")
	if err != nil {
		t.Fatalf("SetFeatureFlagWithUser: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on first insert, got false")
	}
	if flag == nil || flag.FlagValue != true {
		t.Fatalf("flag value = %#v, want FlagValue=true", flag)
	}
}

func TestMockStore_SetFeatureFlagWithUser_Changed_SameValueIsNoOp(t *testing.T) {
	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	ctx := t.Context()

	first, _, err := s.SetFeatureFlagWithUser(ctx, "ff_test_same", true, "user-a")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}

	second, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_same", true, "user-b")
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if changed {
		t.Fatalf("expected Changed=false, got true")
	}
	// UpdatedBy preservation proves the no-op path was taken (otherwise the
	// row would now report "user-b"). ID stability confirms we got the same
	// row back. Together with Changed=false this fully identifies the no-op
	// without relying on wall-clock timing.
	if second.UpdatedBy != "user-a" {
		t.Errorf("UpdatedBy advanced on no-op: got %q, want %q", second.UpdatedBy, "user-a")
	}
	if second.ID != first.ID {
		t.Errorf("row ID changed on no-op: first=%v second=%v", first.ID, second.ID)
	}
}

func TestMockStore_SetFeatureFlagWithUser_Changed_DifferentValueIsChange(t *testing.T) {
	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	ctx := t.Context()

	if _, _, err := s.SetFeatureFlagWithUser(ctx, "ff_test_diff", true, "user-a"); err != nil {
		t.Fatalf("first call: %v", err)
	}
	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_diff", false, "user-b")
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on differing value, got false")
	}
	if flag.FlagValue != false || flag.UpdatedBy != "user-b" {
		t.Errorf("flag = %+v, want FlagValue=false UpdatedBy=user-b", flag)
	}
}

func TestMockStore_SetFeatureFlagWithUser_Changed_RevivalIsChange(t *testing.T) {
	s := mockstore.NewMockStore(mockstore.MockStoreData{})
	ctx := t.Context()

	// Create then soft-delete. DeleteFeatureFlag enforces flag_value=false
	// (CHECK constraint mirrored in mockstore), so create with value=false.
	if _, _, err := s.SetFeatureFlagWithUser(ctx, "ff_test_revival", false, "user-a"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.DeleteFeatureFlag(ctx, "ff_test_revival", "user-a"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Re-set with the same value as before deletion. Must count as Changed=true
	// (a soft-deleted row being revived is a real state change for receivers).
	// The returned row must have nil DeletedAt/DeletedBy.
	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_revival", false, "user-b")
	if err != nil {
		t.Fatalf("revive: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on revival, got false")
	}
	if flag.DeletedAt != nil || flag.DeletedBy != nil {
		t.Errorf("expected deleted_* cleared on revival, got %+v", flag)
	}
}
