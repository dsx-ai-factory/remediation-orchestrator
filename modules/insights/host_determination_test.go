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
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"

	"github.com/neilotoole/slogt"
)

func TestOwnerOfBrokenNodeCurrentOwnership(t *testing.T) {
	for _, tt := range []struct {
		name       string
		events     []*history.NodeHistory
		wantOwner  string
		wantTicket string
	}{
		{
			name: "validation retains engineer",
			events: []*history.NodeHistory{
				{EventType: history.VALIDATION},
				{EventType: history.ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
			},
			wantOwner: "ENGINEER", wantTicket: "TICKET-1",
		},
		{
			name: "legacy closure leaves provider",
			events: []*history.NodeHistory{
				{EventType: history.VALIDATION},
				{EventType: history.ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-2", "status": "CLOSED"}},
				{EventType: history.ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-2", "status": "OPEN"}},
				{EventType: history.ASSIGNED_TO_PROVIDER, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
			},
			wantOwner: "PROVIDER", wantTicket: "TICKET-1",
		},
		{
			name: "all assignments resolved remain automation",
			events: []*history.NodeHistory{
				{EventType: history.ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "true"}},
				{EventType: history.ASSIGNED_TO_ENGINEER, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
			},
			wantOwner: "AUTOMATION",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			owner, ticket := ownerOfBrokenNode(tt.events)
			if owner != tt.wantOwner || ticket != tt.wantTicket {
				t.Fatalf("ownerOfBrokenNode() = %q/%q, want %q/%q", owner, ticket, tt.wantOwner, tt.wantTicket)
			}
		})
	}
}

func TestDetermineOneHostClosureAtSameOccurrenceTime(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	events := []*history.NodeHistory{
		{ID: 1, Hostname: "node-a", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: now, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
		{ID: 2, Hostname: "node-a", EventType: history.ASSIGNED_TO_ENGINEER, OccurredAt: now, Tags: map[string]string{"ticket": "TICKET-1", "resolved": "true"}},
	}
	mod := &Module{}
	got := mod.determineOneHost(t.Context(), nil, events)
	if got.Determination != DeterminationBroken || got.Subdetermination != "AUTOMATION" || got.Ticket != "" {
		t.Fatalf("determination = %+v, want BROKEN/AUTOMATION without a resolved ticket", got)
	}
}

func TestInsights_HostDetermination(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	timePoint := func(i int) time.Time {
		return now.Add(time.Minute * time.Duration(i))
	}
	urs, err := ParseRuleset([]string{
		`partition   !~ ^batch$ => NOT_GPU`,
		`reservation !~ ^(demo_triage|)$ => EXCLUDED`,
		`reason      =~ \[MAINT\] => MAINTENANCE `,
	})
	if err != nil {
		t.Fatal(err)
	}
	mod := &Module{
		urs: urs,
	}

	nodes := []*slurm.Node{
		// UNATTENDED/NOT_GPU
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-001",
			ScontrolState:      []string{"IDLE"},
			ActiveReservations: []string{},
			Partitions:         []string{"cpu"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-002",
			ScontrolState:      []string{"DOWN", "INVALID_REG"},
			ActiveReservations: []string{},
			Partitions:         []string{""},
			Reason:             "corrupt memeory",
			LastBusyAt:         timePoint(-1),
		},
		// UNATTENDED/EXCLUDED
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-011",
			ScontrolState:      []string{"IDLE"},
			ActiveReservations: []string{"demo_firmware_upgrade"},
			Partitions:         []string{"batch"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-012",
			ScontrolState:      []string{"ALLOCATED"},
			ActiveReservations: []string{"res_big_project"},
			Partitions:         []string{"batch"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		// UNATTENDED/MAINTENANCE
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-021",
			ScontrolState:      []string{"DOWN", "MAINTENANCE", "RESERVED"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "[MAINT] with provider",
			LastBusyAt:         timePoint(-1),
		},
		// HEALTHY/UTILIZED
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-031",
			ScontrolState:      []string{"ALLOCATED"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-032",
			ScontrolState:      []string{"MIXED"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		// HEALTHY/UNUTILIZED
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-041",
			ScontrolState:      []string{"IDLE"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "",
			LastBusyAt:         timePoint(-1),
		},
		// HEALTHY/STUNNED
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-051",
			ScontrolState:      []string{"DOWN", "DRAIN"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "[HC] failed",
			LastBusyAt:         timePoint(-1),
		},
		// BROKEN/UNASSIGNED
		{
			ClusterID:          "cluster-001",
			NodeID:             "node-001-061",
			ScontrolState:      []string{"DOWN", "DRAIN"},
			ActiveReservations: []string{""},
			Partitions:         []string{"batch"},
			Reason:             "[HC] failed",
			LastBusyAt:         timePoint(-120),
		},
	}
	history := map[int][]*history.NodeHistory{
		// BROKEN/ENGINEER
		1: {
			{
				CreatedAt:  timePoint(-60),
				OccurredAt: timePoint(-60),
				Hostname:   "node-001-131",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  timePoint(-59),
				OccurredAt: timePoint(-59),
				Hostname:   "node-001-131",
				EventType:  history.ASSIGNED_TO_OPERATOR,
				Tags: map[string]string{
					"ticket":   "OP-123",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  timePoint(-58),
				OccurredAt: timePoint(-58),
				Hostname:   "node-001-131",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-123",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  timePoint(-57),
				OccurredAt: timePoint(-57),
				Hostname:   "node-001-131",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-123",
					"resolved": "true",
					"status":   "CLOSED",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  timePoint(-56),
				OccurredAt: timePoint(-56),
				Hostname:   "node-001-131",
				EventType:  history.ASSIGNED_TO_ENGINEER,
				Tags: map[string]string{
					"ticket":   "ENG-123",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
		},
		// BROKEN/AUTOMATION - was quarantined, but VALIDATION exits quarantine
		2: {
			{
				CreatedAt:  timePoint(-60),
				OccurredAt: timePoint(-60),
				Hostname:   "node-001-141",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  timePoint(-59),
				OccurredAt: timePoint(-59),
				Hostname:   "node-001-141",
				EventType:  history.DIAGNOSED,
				Tags:       map[string]string{"reason": "gpu"},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  timePoint(-58),
				OccurredAt: timePoint(-58),
				Hostname:   "node-001-141",
				EventType:  history.QUARANTINE,
				Tags:       map[string]string{"reason": "bulk_action"},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  timePoint(-57),
				OccurredAt: timePoint(-57),
				Hostname:   "node-001-141",
				EventType:  history.VALIDATION,
				Tags:       map[string]string{"status": "START"},
				ClusterID:  "cluster-001",
			},
		},
		// BROKEN/QUARANTINE - node held for bulk action
		3: {
			{
				CreatedAt:  timePoint(-60),
				OccurredAt: timePoint(-60),
				Hostname:   "node-001-151",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  timePoint(-59),
				OccurredAt: timePoint(-59),
				Hostname:   "node-001-151",
				EventType:  history.QUARANTINE,
				Tags: map[string]string{
					"reason": "batch_gpu_replacement",
					"ticket": "TICKET-999",
				},
				ClusterID: "cluster-001",
			},
		},
	}

	// hostname -> determination + subdetermination
	expected := map[string]string{
		"node-001-001": "UNATTENDED/NOT_GPU",
		"node-001-002": "UNATTENDED/NOT_GPU",
		"node-001-011": "UNATTENDED/EXCLUDED",
		"node-001-012": "UNATTENDED/EXCLUDED",
		"node-001-021": "UNATTENDED/MAINTENANCE",
		"node-001-131": "BROKEN/ENGINEER",
		"node-001-141": "BROKEN/AUTOMATION",
		"node-001-151": "BROKEN/QUARANTINE",
		"node-001-031": "HEALTHY/UTILIZED",
		"node-001-032": "HEALTHY/UTILIZED",
		"node-001-041": "HEALTHY/UNUTILIZED",
		"node-001-051": "HEALTHY/STUNNED",
		"node-001-061": "BROKEN/UNASSIGNED",
	}
	expectedPaths := map[string]string{
		"node-001-001": "determination.UNATTENDED.NOT_GPU.unattended_ruleset",
		"node-001-002": "determination.UNATTENDED.NOT_GPU.unattended_ruleset",
		"node-001-011": "determination.UNATTENDED.EXCLUDED.unattended_ruleset",
		"node-001-012": "determination.UNATTENDED.EXCLUDED.unattended_ruleset",
		"node-001-021": "determination.UNATTENDED.MAINTENANCE.unattended_ruleset",
		"node-001-131": "determination.BROKEN.ENGINEER.history_owner",
		"node-001-141": "determination.BROKEN.AUTOMATION.history_owner",
		"node-001-151": "determination.BROKEN.QUARANTINE.history_owner",
		"node-001-031": "",
		"node-001-032": "",
		"node-001-041": "",
		"node-001-051": "",
		"node-001-061": "determination.BROKEN.UNASSIGNED.slurm_down",
	}
	actual := map[string]string{}
	actualPaths := map[string]string{}
	hostDeterminations := mod.determineAllHosts(ctx, nodes, nil, history)
	for _, node := range hostDeterminations {
		actual[node.Hostname] = node.Determination + "/" + node.Subdetermination
		actualPaths[node.Hostname] = node.ClassificationPath
	}
	if !reflect.DeepEqual(expected, actual) {
		t.Fatal(actual)
	}
	for hostname, expectedPath := range expectedPaths {
		if actualPaths[hostname] != expectedPath {
			t.Errorf("ClassificationPath for %s: got %q, want %q", hostname, actualPaths[hostname], expectedPath)
		}
	}
}

// Without breakfix history, provider reservations and ownership tags in the drain
// reason do not assign an owner: the node is broken and unassigned. Ownership
// comes only from breakfix history.
func TestDetermineOneHostIgnoresOwnershipHintsWithoutHistory(t *testing.T) {
	urs, err := ParseRuleset([]string{`reservation =~ ^demo_provider_repair$ =>`})
	if err != nil {
		t.Fatal(err)
	}
	mod := &Module{urs: urs}
	stale := time.Now().Add(-time.Hour)
	hints := map[string]struct {
		reservations []string
		reason       string
	}{
		"provider repair reservation": {reservations: []string{"demo_provider_repair"}},
		"provider ticket reason":      {reason: "[J] PROV-1234; node failed health check"},
		"operator ticket tag":         {reason: "[J] OPS-42; pending"},
		"operator maintenance tag":    {reason: "[M] firmware update"},
		"operator hold tag":           {reason: "[T] link cleaning"},
	}
	states := map[string]struct {
		state []string
		path  string
	}{
		"idle": {state: []string{"IDLE", "DRAIN"}, path: "determination.BROKEN.UNASSIGNED.slurm_idle_bad_state"},
		"down": {state: []string{"DOWN", "DRAIN"}, path: "determination.BROKEN.UNASSIGNED.slurm_down"},
	}
	for hintName, hint := range hints {
		for stateName, state := range states {
			t.Run(hintName+"/"+stateName, func(t *testing.T) {
				node := &slurm.Node{
					ClusterID:          "192.0.2.10",
					NodeID:             "gpu-001",
					Partitions:         []string{"batch"},
					ActiveReservations: hint.reservations,
					Reason:             hint.reason,
					ScontrolState:      state.state,
					LastBusyAt:         stale,
					ReasonChangedAt:    stale,
				}
				got := mod.determineOneHost(context.Background(), node, nil)
				if got.Determination != DeterminationBroken || got.Subdetermination != SubdeterminationBrokenUnassigned || got.ClassificationPath != state.path {
					t.Errorf("determineOneHost() = %s/%s %s, want BROKEN/UNASSIGNED %s", got.Determination, got.Subdetermination, got.ClassificationPath, state.path)
				}
			})
		}
	}
}

func TestModule_RecidivousHosts_OptionalRecidivismModule(t *testing.T) {
	ctx := context.Background()
	logger := slogt.New(t)

	// Create a module with nil recidivism module (simulating optional module)
	mod := &Module{
		recidivismModule: nil,
		logger:           logger,
	}

	recidivists, err := mod.RecidivousHosts(ctx)
	if err != nil {
		t.Fatalf("RecidivousHosts() returned error when recidivism module is nil: %v", err)
	}

	if recidivists == nil {
		t.Fatal("RecidivousHosts() returned nil instead of empty slice")
	}

	if len(recidivists) != 0 {
		t.Fatalf("RecidivousHosts() returned %d recidivists, expected 0", len(recidivists))
	}
}

func TestModule_DetermineAllHostsNoSlurm(t *testing.T) {
	ctx := context.Background()
	logger := slogt.New(t)

	mod := &Module{
		logger: logger,
	}

	currentTime := time.Now()

	history := map[int][]*history.NodeHistory{
		// BROKEN/ENGINEER
		1: {
			{
				CreatedAt:  currentTime.Add(-60 * time.Minute),
				OccurredAt: currentTime.Add(-60 * time.Minute),
				Hostname:   "node-001-200",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-59 * time.Minute),
				OccurredAt: currentTime.Add(-59 * time.Minute),
				Hostname:   "node-001-200",
				EventType:  history.ASSIGNED_TO_OPERATOR,
				Tags: map[string]string{
					"ticket":   "OP-200",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-58 * time.Minute),
				OccurredAt: currentTime.Add(-58 * time.Minute),
				Hostname:   "node-001-200",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-200",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-57 * time.Minute),
				OccurredAt: currentTime.Add(-57 * time.Minute),
				Hostname:   "node-001-200",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-200",
					"resolved": "true",
					"status":   "CLOSED",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-56 * time.Minute),
				OccurredAt: currentTime.Add(-56 * time.Minute),
				Hostname:   "node-001-200",
				EventType:  history.ASSIGNED_TO_ENGINEER,
				Tags: map[string]string{
					"ticket":   "ENG-200",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
		},
		// BROKEN/AUTOMATION
		2: {
			{
				CreatedAt:  currentTime.Add(-60 * time.Minute),
				OccurredAt: currentTime.Add(-60 * time.Minute),
				Hostname:   "node-001-201",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-59 * time.Minute),
				OccurredAt: currentTime.Add(-59 * time.Minute),
				Hostname:   "node-001-201",
				EventType:  history.DIAGNOSED,
				Tags:       map[string]string{"reason": "gpu"},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-57 * time.Minute),
				OccurredAt: currentTime.Add(-57 * time.Minute),
				Hostname:   "node-001-201",
				EventType:  history.VALIDATION,
				Tags:       map[string]string{"status": "START"},
				ClusterID:  "cluster-001",
			},
		},
		// BROKEN/PROVIDER
		3: {
			{
				CreatedAt:  currentTime.Add(-60 * time.Minute),
				OccurredAt: currentTime.Add(-60 * time.Minute),
				Hostname:   "node-001-202",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-59 * time.Minute),
				OccurredAt: currentTime.Add(-59 * time.Minute),
				Hostname:   "node-001-202",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-202",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
		},
		// BROKEN/OPERATOR
		4: {
			{
				CreatedAt:  currentTime.Add(-60 * time.Minute),
				OccurredAt: currentTime.Add(-60 * time.Minute),
				Hostname:   "node-001-203",
				EventType:  history.ENTERED_BREAKFIX,
				Tags:       map[string]string{},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-59 * time.Minute),
				OccurredAt: currentTime.Add(-59 * time.Minute),
				Hostname:   "node-001-203",
				EventType:  history.DIAGNOSED,
				Tags:       map[string]string{"reason": "gpu"},
				ClusterID:  "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-58 * time.Minute),
				OccurredAt: currentTime.Add(-58 * time.Minute),
				Hostname:   "node-001-203",
				EventType:  history.ASSIGNED_TO_PROVIDER,
				Tags: map[string]string{
					"ticket":   "CSP-203",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
			{
				CreatedAt:  currentTime.Add(-57 * time.Minute),
				OccurredAt: currentTime.Add(-57 * time.Minute),
				Hostname:   "node-001-203",
				EventType:  history.ASSIGNED_TO_OPERATOR,
				Tags: map[string]string{
					"ticket":   "OP-203",
					"resolved": "false",
					"status":   "OPEN",
				},
				ClusterID: "cluster-001",
			},
		},
	}

	expected := map[string]string{
		"node-001-200": "BROKEN/ENGINEER",
		"node-001-201": "BROKEN/AUTOMATION",
		"node-001-202": "BROKEN/PROVIDER",
		"node-001-203": "BROKEN/OPERATOR",
	}
	expectedPaths := map[string]string{
		"node-001-200": "determination.BROKEN.ENGINEER.history_owner",
		"node-001-201": "determination.BROKEN.AUTOMATION.history_owner",
		"node-001-202": "determination.BROKEN.PROVIDER.history_owner",
		"node-001-203": "determination.BROKEN.OPERATOR.history_owner",
	}

	actual := map[string]string{}
	actualPaths := map[string]string{}
	hostDeterminations := mod.determineAllHosts(ctx, nil, nil, history)
	for _, node := range hostDeterminations {
		if actual[node.Hostname] != "" {
			t.Errorf("hostname %s appears multiple times in the host determinations", node.Hostname)
		}
		actual[node.Hostname] = node.Determination + "/" + node.Subdetermination
		actualPaths[node.Hostname] = node.ClassificationPath
	}
	if !reflect.DeepEqual(expected, actual) {
		t.Fatal(actual)
	}
	for hostname, expectedPath := range expectedPaths {
		if actualPaths[hostname] != expectedPath {
			t.Errorf("ClassificationPath for %s: got %q, want %q", hostname, actualPaths[hostname], expectedPath)
		}
	}
}
