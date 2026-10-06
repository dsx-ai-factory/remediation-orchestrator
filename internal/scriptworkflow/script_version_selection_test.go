// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
)

// Regression test: when stable=0% and latest=100%, distribution-based routing
// evaluated 100 < 100 = false and incorrectly routed to stable.
func TestSelectScriptVersion(t *testing.T) {
	tests := []struct {
		name             string
		numVersions      int
		stablePercentage *int // nil = no stable designation
		wantVersionIndex int  // 0 = v1, 1 = v2
		wantDesignation  store.ScriptVersionDesignation
	}{
		{
			name:             "no stable configured, falls back to latest",
			numVersions:      1,
			stablePercentage: nil,
			wantVersionIndex: 0,
			wantDesignation:  store.ScriptVersionDesignationLatest,
		},
		{
			name:             "stable at 0%, latest at 100% always routes to latest",
			numVersions:      2,
			stablePercentage: ptr(0),
			wantVersionIndex: 1,
			wantDesignation:  store.ScriptVersionDesignationLatest,
		},
		{
			name:             "stable at 100%, latest at 0% routes to stable",
			numVersions:      2,
			stablePercentage: ptr(100),
			wantVersionIndex: 0,
			wantDesignation:  store.ScriptVersionDesignationStable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			st := mockstore.NewMockStore(mockstore.MockStoreData{})

			var scripts []*scriptrt.Script
			for i := range tt.numVersions {
				s, addErr := st.AddNewScript(ctx, "break_fix.star", "# v", "test-user")
				if addErr != nil {
					t.Fatalf("add script %d: %v", i, addErr)
				}
				scripts = append(scripts, s)
			}

			if tt.stablePercentage != nil {
				err := st.UpdateVersionTrafficPercentage(ctx, scripts[0].ID, store.ScriptVersionDesignationStable, *tt.stablePercentage, "test-user")
				if err != nil {
					t.Fatalf("set stable: %v", err)
				}
			}

			swa := &scriptWorkflowActivities{store: st}
			result, err := swa.selectScriptVersion(ctx, selectScriptVersionArgs{ScriptName: "break_fix.star"})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			want := scripts[tt.wantVersionIndex]
			if result.Script.ID != want.ID {
				t.Errorf("Script.ID = %s, want %s", result.Script.ID, want.ID)
			}
			if result.Designation != tt.wantDesignation {
				t.Errorf("Designation = %q, want %q", result.Designation, tt.wantDesignation)
			}
		})
	}
}

func ptr(v int) *int { return &v }
