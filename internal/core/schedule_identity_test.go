// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

func TestTenantScopedScheduleID(t *testing.T) {
	tests := []struct {
		name       string
		tenantUUID string
		tenantID   string
		originalID string
		want       string
	}{
		{
			name:       "empty tenant keeps original ID",
			tenantUUID: "",
			tenantID:   "",
			originalID: "schedule_sync_nodes_table_from_slurm",
			want:       "schedule_sync_nodes_table_from_slurm",
		},
		{
			name:       "default tenant keeps original ID",
			tenantUUID: tenant.DefaultTenantUUID.String(),
			tenantID:   tenant.DefaultTenantID,
			originalID: "schedule_sync_nodes_table_from_slurm",
			want:       "schedule_sync_nodes_table_from_slurm",
		},
		{
			name:       "non-default tenant gets tenantID and tenantUUID prefix",
			tenantUUID: "11111111-1111-1111-1111-111111111111",
			tenantID:   "pdx-prod",
			originalID: "schedule_sync_nodes_table_from_slurm",
			want:       "pdx-prod:11111111-1111-1111-1111-111111111111:schedule_sync_nodes_table_from_slurm",
		},
		{
			name:       "non-default tenant without UUID keeps legacy tenantID prefix",
			tenantUUID: "",
			tenantID:   "pdx-prod",
			originalID: "schedule_sync_nodes_table_from_slurm",
			want:       "pdx-prod:schedule_sync_nodes_table_from_slurm",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TenantScopedScheduleID(tt.tenantUUID, tt.tenantID, tt.originalID)
			if got != tt.want {
				t.Fatalf("TenantScopedScheduleID(%q, %q, %q) = %q, want %q", tt.tenantUUID, tt.tenantID, tt.originalID, got, tt.want)
			}
		})
	}
}

func TestScheduleOriginalIDForTenant(t *testing.T) {
	tests := []struct {
		name         string
		scheduleID   string
		tenantUUID   string
		tenantID     string
		wantOriginal string
		wantOK       bool
	}{
		{
			name:         "default tenant owns unprefixed schedule",
			scheduleID:   "schedule_script-job",
			tenantUUID:   tenant.DefaultTenantUUID.String(),
			tenantID:     tenant.DefaultTenantID,
			wantOriginal: "schedule_script-job",
			wantOK:       true,
		},
		{
			name:         "default tenant owns matching UUID prefix",
			scheduleID:   "default:" + tenant.DefaultTenantUUID.String() + ":schedule_script-job",
			tenantUUID:   tenant.DefaultTenantUUID.String(),
			tenantID:     tenant.DefaultTenantID,
			wantOriginal: "schedule_script-job",
			wantOK:       true,
		},
		{
			name:       "default tenant does not own another tenant UUID",
			scheduleID: "default:22222222-2222-2222-2222-222222222222:schedule_script-job",
			tenantUUID: tenant.DefaultTenantUUID.String(),
			tenantID:   tenant.DefaultTenantID,
			wantOK:     false,
		},
		{
			name:         "non-default tenant owns matching UUID prefix",
			scheduleID:   "pdx-prod:11111111-1111-1111-1111-111111111111:schedule_script-job",
			tenantUUID:   "11111111-1111-1111-1111-111111111111",
			tenantID:     "pdx-prod",
			wantOriginal: "schedule_script-job",
			wantOK:       true,
		},
		{
			name:         "non-default tenant owns matching UUID after tenant ID rename",
			scheduleID:   "old-pdx-prod:11111111-1111-1111-1111-111111111111:schedule_script-job",
			tenantUUID:   "11111111-1111-1111-1111-111111111111",
			tenantID:     "pdx-prod",
			wantOriginal: "schedule_script-job",
			wantOK:       true,
		},
		{
			name:         "non-default tenant owns matching legacy prefix",
			scheduleID:   "pdx-prod:schedule_script-job",
			tenantUUID:   "11111111-1111-1111-1111-111111111111",
			tenantID:     "pdx-prod",
			wantOriginal: "schedule_script-job",
			wantOK:       true,
		},
		{
			name:       "non-default tenant does not own another tenant prefix",
			scheduleID: "dfw-prod:schedule_script-job",
			tenantUUID: "11111111-1111-1111-1111-111111111111",
			tenantID:   "pdx-prod",
			wantOK:     false,
		},
		{
			name:       "non-default tenant does not own prefix lookalike",
			scheduleID: "pdx-prod-canary:schedule_script-job",
			tenantUUID: "11111111-1111-1111-1111-111111111111",
			tenantID:   "pdx-prod",
			wantOK:     false,
		},
		{
			name:       "non-default tenant does not own another tenant UUID",
			scheduleID: "pdx-prod:22222222-2222-2222-2222-222222222222:schedule_script-job",
			tenantUUID: "11111111-1111-1111-1111-111111111111",
			tenantID:   "pdx-prod",
			wantOK:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotOriginal, gotOK := ScheduleOriginalIDForTenant(tt.scheduleID, tt.tenantUUID, tt.tenantID)
			if gotOriginal != tt.wantOriginal || gotOK != tt.wantOK {
				t.Fatalf("ScheduleOriginalIDForTenant(%q, %q, %q) = (%q, %v), want (%q, %v)", tt.scheduleID, tt.tenantUUID, tt.tenantID, gotOriginal, gotOK, tt.wantOriginal, tt.wantOK)
			}
		})
	}
}
