// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package pgxstore_test

import (
	"testing"
)

func TestSetFeatureFlagWithUser_Changed_FirstInsert(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()

	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_first_insert", true, "user-a")
	if err != nil {
		t.Fatalf("SetFeatureFlagWithUser: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on first insert, got false")
	}
	if flag == nil {
		t.Fatalf("expected non-nil flag")
	}
	if flag.FlagValue != true {
		t.Errorf("FlagValue = %v, want true", flag.FlagValue)
	}
	if flag.UpdatedBy != "user-a" {
		t.Errorf("UpdatedBy = %q, want %q", flag.UpdatedBy, "user-a")
	}
}

func TestSetFeatureFlagWithUser_Changed_SameValueIsNoOp(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()

	first, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_same_value", true, "user-a")
	if err != nil {
		t.Fatalf("first SetFeatureFlagWithUser: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on first insert, got false")
	}

	second, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_same_value", true, "user-b")
	if err != nil {
		t.Fatalf("second SetFeatureFlagWithUser: %v", err)
	}
	if changed {
		t.Fatalf("expected Changed=false on same-value rewrite, got true")
	}
	if second == nil {
		t.Fatalf("expected non-nil flag on no-op")
	}
	// UpdatedBy preservation proves the DO UPDATE SET clause did not run; if it
	// had, the row would now report "user-b". Combined with Changed=false, this
	// uniquely identifies the no-op path without depending on wall-clock timing.
	if second.UpdatedBy != "user-a" {
		t.Errorf("UpdatedBy advanced on no-op: got %q, want %q", second.UpdatedBy, "user-a")
	}
	if second.ID != first.ID {
		t.Errorf("row ID changed on no-op: first=%v second=%v", first.ID, second.ID)
	}
}

func TestSetFeatureFlagWithUser_Changed_DifferentValueIsChange(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()

	if _, _, err := s.SetFeatureFlagWithUser(ctx, "ff_test_diff_value", true, "user-a"); err != nil {
		t.Fatalf("first SetFeatureFlagWithUser: %v", err)
	}

	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_diff_value", false, "user-b")
	if err != nil {
		t.Fatalf("second SetFeatureFlagWithUser: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on differing value, got false")
	}
	if flag.FlagValue != false {
		t.Errorf("FlagValue = %v, want false", flag.FlagValue)
	}
	if flag.UpdatedBy != "user-b" {
		t.Errorf("UpdatedBy = %q, want %q", flag.UpdatedBy, "user-b")
	}
}

func TestSetFeatureFlagWithUser_Changed_RevivalIsChange(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()

	// Create then soft-delete the flag. DeleteFeatureFlag enforces flag_value=false
	// (CHECK constraint), so create with value=false.
	if _, _, err := s.SetFeatureFlagWithUser(ctx, "ff_test_revival", false, "user-a"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.DeleteFeatureFlag(ctx, "ff_test_revival", "user-a"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// Re-set with the same value as before deletion. The partial unique index
	// excludes soft-deleted rows from conflict detection, so the INSERT path
	// runs and creates a fresh active row. Returned row must have nil
	// DeletedAt/DeletedBy and Changed=true so receivers re-acknowledge the flag.
	flag, changed, err := s.SetFeatureFlagWithUser(ctx, "ff_test_revival", false, "user-b")
	if err != nil {
		t.Fatalf("revive: %v", err)
	}
	if !changed {
		t.Fatalf("expected Changed=true on revival, got false")
	}
	if flag.DeletedAt != nil {
		t.Errorf("expected DeletedAt to be nil on revived row, got %v", flag.DeletedAt)
	}
	if flag.DeletedBy != nil {
		t.Errorf("expected DeletedBy to be nil on revived row, got %v", *flag.DeletedBy)
	}
}
