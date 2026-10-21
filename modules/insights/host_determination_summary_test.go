// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/hostinventory"
)

func TestDetermineOneSummaryHost(t *testing.T) {
	engineer := []*history.NodeHistory{
		{EventType: history.ENTERED_BREAKFIX, OccurredAt: time.Now().Add(-2 * time.Hour)},
		{EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: time.Now().Add(-time.Hour), Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
	}
	gpu := hostinventory.HostSummary{ClusterID: "site", Hostname: "host", CountGPUs: 8}
	with := func(edit func(*hostinventory.HostSummary)) hostinventory.HostSummary {
		s := gpu
		edit(&s)
		return s
	}

	for _, tt := range []struct {
		name    string
		summary hostinventory.HostSummary
		history []*history.NodeHistory
		want    HostDetermination
	}{
		{
			name:    "no GPUs",
			summary: with(func(s *hostinventory.HostSummary) { s.CountGPUs = 0; s.IsRequestRepair = true }),
			want:    HostDetermination{Determination: DeterminationUnattended, Subdetermination: "NOT_GPU", ClassificationPath: "determination.UNATTENDED.NOT_GPU.inventory_no_gpu"},
		},
		{
			name:    "repair request without history belongs to automation",
			summary: with(func(s *hostinventory.HostSummary) { s.IsRequestRepair = true; s.Status = "Ready" }),
			want:    HostDetermination{Determination: DeterminationBroken, Subdetermination: "AUTOMATION", ClassificationPath: "determination.BROKEN.AUTOMATION.inventory_request_repair"},
		},
		{
			name:    "repair request owner comes from history",
			summary: with(func(s *hostinventory.HostSummary) { s.IsRequestRepair = true; s.IsUnderMaintenance = true }),
			history: engineer,
			want:    HostDetermination{Determination: DeterminationBroken, Subdetermination: "ENGINEER", Ticket: "TICKET-1", ClassificationPath: "determination.BROKEN.ENGINEER.inventory_request_repair"},
		},
		{
			name:    "maintenance flag",
			summary: with(func(s *hostinventory.HostSummary) { s.IsUnderMaintenance = true; s.Status = "Ready" }),
			want:    HostDetermination{Determination: DeterminationUnattended, Subdetermination: "MAINTENANCE", ClassificationPath: "determination.UNATTENDED.MAINTENANCE.inventory_maintenance"},
		},
		{
			name:    "ready with instance",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Ready"; s.HasInstance = true }),
			want:    HostDetermination{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
		},
		{
			name:    "ready without instance",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Ready" }),
			want:    HostDetermination{Determination: DeterminationHealthy, Subdetermination: "UNUTILIZED"},
		},
		{
			name:    "in use",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "InUse" }),
			want:    HostDetermination{Determination: DeterminationHealthy, Subdetermination: "UTILIZED"},
		},
		{
			name:    "maintenance status",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Maintenance" }),
			want:    HostDetermination{Determination: DeterminationUnattended, Subdetermination: "MAINTENANCE", ClassificationPath: "determination.UNATTENDED.MAINTENANCE.inventory_maintenance"},
		},
		{
			name:    "decommissioned is excluded",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Decommissioned" }),
			want:    HostDetermination{Determination: DeterminationUnattended, Subdetermination: "EXCLUDED", ClassificationPath: "determination.UNATTENDED.EXCLUDED.inventory_decommissioned"},
		},
		{
			name:    "error without repair request is unassigned",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Error" }),
			want:    HostDetermination{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenUnassigned, ClassificationPath: "determination.BROKEN.UNASSIGNED.inventory_error"},
		},
		{
			name:    "unrecognized status",
			summary: with(func(s *hostinventory.HostSummary) { s.Status = "Rebooting" }),
			want:    HostDetermination{Determination: DeterminationBroken, Subdetermination: SubdeterminationBrokenUnassigned, ClassificationPath: "determination.BROKEN.UNASSIGNED.inventory_catchall"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := (&Module{}).determineOneSummaryHost(tt.summary, tt.history)
			if got.ClusterID != "site" || got.Hostname != "host" {
				t.Errorf("host = %q/%q, want site/host", got.ClusterID, got.Hostname)
			}
			if got.Determination != tt.want.Determination || got.Subdetermination != tt.want.Subdetermination ||
				got.Ticket != tt.want.Ticket || got.ClassificationPath != tt.want.ClassificationPath {
				t.Errorf("determination = %s/%s ticket=%q path=%q, want %s/%s ticket=%q path=%q",
					got.Determination, got.Subdetermination, got.Ticket, got.ClassificationPath,
					tt.want.Determination, tt.want.Subdetermination, tt.want.Ticket, tt.want.ClassificationPath)
			}
		})
	}
}

func TestDetermineAllHostsIncludesHostSummaries(t *testing.T) {
	summaries := []hostinventory.HostSummary{
		{ClusterID: "site", Hostname: "inventory-ready", CountGPUs: 8, Status: "Ready"},
		{ClusterID: "site", Hostname: "inventory-broken", CountGPUs: 8, Status: "Error"},
	}
	brokenHistory := map[int][]*history.NodeHistory{
		1: {{ClusterID: "site", Hostname: "inventory-broken", EventType: history.ENTERED_BREAKFIX, OccurredAt: time.Now().Add(-time.Hour)}},
	}
	got := (&Module{}).determineAllHosts(t.Context(), nil, summaries, brokenHistory)

	byHost := map[string]*HostDetermination{}
	for _, d := range got {
		if byHost[d.Hostname] != nil {
			t.Fatalf("host %s determined twice", d.Hostname)
		}
		byHost[d.Hostname] = d
	}
	if len(byHost) != 2 {
		t.Fatalf("determinations = %+v, want one per inventory host", got)
	}
	if d := byHost["inventory-ready"]; d.Determination != DeterminationHealthy {
		t.Errorf("inventory-ready = %+v", d)
	}
	if d := byHost["inventory-broken"]; d.Determination != DeterminationBroken {
		t.Errorf("inventory-broken = %+v", d)
	}
}
