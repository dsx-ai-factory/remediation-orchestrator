// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcs_test

import (
	"slices"
	"testing"
	"time"

	. "github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

func TestClusterTopologyTracksDomainMembership(t *testing.T) {
	cluster := NewClusterState("node-2", "node-1", "node-3")
	if err := cluster.SetNodeDomain("node-2", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-2: %v", err)
	}
	if err := cluster.SetNodeDomain("node-1", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-1: %v", err)
	}
	if err := cluster.SetNodeDomain("node-3", "rack-b"); err != nil {
		t.Fatalf("SetNodeDomain node-3: %v", err)
	}

	domain, ok := cluster.GetDomainName("node-1")
	if !ok || domain != "rack-a" {
		t.Fatalf("GetDomainName(node-1) = %q, %v; want rack-a, true", domain, ok)
	}

	wantRackA := []string{"node-1", "node-2"}
	if got := cluster.GetDomainNodes("rack-a"); !slices.Equal(got, wantRackA) {
		t.Fatalf("GetDomainNodes(rack-a) = %v, want %v", got, wantRackA)
	}
}

func TestClusterTopologyTracksRackSeparatelyFromDomain(t *testing.T) {
	cluster := NewClusterState("fabric001-R01-T01", "fabric001-R02-T01")
	for _, nodeID := range []string{"fabric001-R01-T01", "fabric001-R02-T01"} {
		if err := cluster.SetNodeDomain(nodeID, "fabric001"); err != nil {
			t.Fatalf("SetNodeDomain(%s): %v", nodeID, err)
		}
	}
	if err := cluster.SetNodeRack("fabric001-R01-T01", "fabric001-R01"); err != nil {
		t.Fatalf("SetNodeRack rack 1: %v", err)
	}
	if err := cluster.SetNodeRack("fabric001-R02-T01", "fabric001-R02"); err != nil {
		t.Fatalf("SetNodeRack rack 2: %v", err)
	}

	for nodeID, wantRack := range map[string]string{
		"fabric001-R01-T01": "fabric001-R01",
		"fabric001-R02-T01": "fabric001-R02",
	} {
		if domain, ok := cluster.GetDomainName(nodeID); !ok || domain != "fabric001" {
			t.Errorf("GetDomainName(%s) = %q, %v; want fabric001, true", nodeID, domain, ok)
		}
		if rack, ok := cluster.GetRackName(nodeID); !ok || rack != wantRack {
			t.Errorf("GetRackName(%s) = %q, %v; want %s, true", nodeID, rack, ok, wantRack)
		}
	}
}

func TestClusterTopologyMovesAndClearsDomainMembership(t *testing.T) {
	cluster := NewClusterState("node-1", "node-2")
	if err := cluster.SetNodeDomain("node-1", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-1 rack-a: %v", err)
	}
	if err := cluster.SetNodeDomain("node-2", "rack-a"); err != nil {
		t.Fatalf("SetNodeDomain node-2 rack-a: %v", err)
	}
	if err := cluster.SetNodeDomain("node-1", "rack-b"); err != nil {
		t.Fatalf("SetNodeDomain node-1 rack-b: %v", err)
	}

	if got := cluster.GetDomainNodes("rack-a"); !slices.Equal(got, []string{"node-2"}) {
		t.Fatalf("GetDomainNodes(rack-a) after move = %v, want [node-2]", got)
	}
	if got := cluster.GetDomainNodes("rack-b"); !slices.Equal(got, []string{"node-1"}) {
		t.Fatalf("GetDomainNodes(rack-b) after move = %v, want [node-1]", got)
	}

	if err := cluster.SetNodeDomain("node-1", ""); err != nil {
		t.Fatalf("clear node-1 domain: %v", err)
	}
	if _, ok := cluster.GetDomainName("node-1"); ok {
		t.Fatal("GetDomainName(node-1) after clear returned ok=true")
	}
	if got := cluster.GetDomainNodes("rack-b"); len(got) != 0 {
		t.Fatalf("GetDomainNodes(rack-b) after clear = %v, want []", got)
	}

	cluster.AddNode("node-2")
	if _, ok := cluster.GetDomainName("node-2"); ok {
		t.Fatal("AddNode should reset node-2 domain membership")
	}
}

func TestClusterTopologyRejectsUnknownNode(t *testing.T) {
	cluster := NewClusterState()
	if err := cluster.SetNodeDomain("missing", "rack-a"); err == nil {
		t.Fatal("SetNodeDomain missing node succeeded, want error")
	}
}

func TestCloneSlurmStateCopiesSnapshot(t *testing.T) {
	updatedAt := time.Date(2026, 6, 7, 9, 30, 0, 0, time.UTC)
	reasonChangedAt := updatedAt.Add(-time.Hour)
	lastBusyAt := updatedAt.Add(-2 * time.Hour)
	nodes := []NodeState{
		{
			ID:              "node-1",
			Domain:          "rack-a",
			Rack:            "rack-a-leaf",
			SlurmState:      SlurmAlloc,
			SlurmFlags:      map[SlurmFlag]bool{SlurmFlagDrain: true, SlurmFlagMaint: true, SlurmFlag("FALSE_FLAG"): false},
			DrainReason:     "[A] Automation",
			Partitions:      []string{"batch", "debug"},
			Stale:           true,
			UpdatedAt:       updatedAt,
			LastBusyAt:      lastBusyAt,
			ReasonChangedAt: reasonChangedAt,
			Reservations:    map[string]bool{"res-a": true, "disabled-res": false},
			Faults:          map[string]Fault{"ignored": {ID: "ignored"}},
		},
	}
	reservations := []Reservation{
		{
			Name:      "res-a",
			Nodes:     map[string]bool{"node-1": true},
			Flags:     map[SlurmFlag]bool{SlurmFlagMaint: true},
			StartTime: "now",
			EndTime:   "2099-01-01T00:00:00Z",
		},
		{
			Name:  "res-from-reservation",
			Nodes: map[string]bool{"node-1": true},
		},
	}

	cluster := NewClusterState("old-node")
	cluster.SetClusterID("old-cluster")
	if err := cluster.CloneSlurmState(nodes, reservations); err != nil {
		t.Fatalf("CloneSlurmState failed: %v", err)
	}
	nodes[0].Partitions[0] = "mutated"
	nodes[0].Reservations["mutated-res"] = true
	reservations[0].Flags[SlurmFlagMaint] = false

	if got := cluster.ClusterID(); got != "old-cluster" {
		t.Fatalf("ClusterID = %q, want old-cluster (CloneSlurmState must preserve it)", got)
	}
	if _, ok := cluster.GetNode("old-node"); ok {
		t.Fatal("old-node should not remain after cloning Slurm state")
	}

	node, ok := cluster.GetNode("node-1")
	if !ok {
		t.Fatal("node-1 not found")
	}
	if node.SlurmState != SlurmAlloc {
		t.Fatalf("SlurmState = %q, want %q", node.SlurmState, SlurmAlloc)
	}
	if !node.SlurmFlags[SlurmFlagDrain] || !node.SlurmFlags[SlurmFlagMaint] {
		t.Fatalf("SlurmFlags = %v, want DRAIN and MAINT", node.SlurmFlags)
	}
	if node.SlurmFlags[SlurmFlag("FALSE_FLAG")] {
		t.Fatalf("SlurmFlags = %v, did not want FALSE_FLAG", node.SlurmFlags)
	}
	if !slices.Equal(node.Partitions, []string{"batch", "debug"}) {
		t.Fatalf("Partitions = %v, want [batch debug]", node.Partitions)
	}
	if !node.Reservations["res-a"] || !node.Reservations["res-from-reservation"] || node.Reservations["disabled-res"] || node.Reservations["mutated-res"] {
		t.Fatalf("Reservations = %v, want res-a and res-from-reservation", node.Reservations)
	}
	if len(node.Faults) != 0 {
		t.Fatalf("Faults = %v, want no cloned faults", node.Faults)
	}
	if node.UpdatedAt != updatedAt || node.LastBusyAt != lastBusyAt || node.ReasonChangedAt != reasonChangedAt {
		t.Fatalf("timestamps not preserved: updated=%v lastBusy=%v reasonChanged=%v", node.UpdatedAt, node.LastBusyAt, node.ReasonChangedAt)
	}
	if domain, domainOK := cluster.GetDomainName("node-1"); !domainOK || domain != "rack-a" {
		t.Fatalf("GetDomainName(node-1) = %q, %v; want rack-a, true", domain, domainOK)
	}
	if rack, rackOK := cluster.GetRackName("node-1"); !rackOK || rack != "rack-a-leaf" {
		t.Fatalf("GetRackName(node-1) = %q, %v; want rack-a-leaf, true", rack, rackOK)
	}

	reservation, ok := cluster.GetReservation("res-a")
	if !ok {
		t.Fatal("res-a not found")
	}
	if !reservation.Nodes["node-1"] {
		t.Fatalf("reservation nodes = %v, want node-1", reservation.Nodes)
	}
	if !reservation.Flags[SlurmFlagMaint] {
		t.Fatalf("reservation flags = %v, want MAINT", reservation.Flags)
	}
	reservation, ok = cluster.GetReservation("res-from-reservation")
	if !ok {
		t.Fatal("res-from-reservation not found")
	}
	if !reservation.Nodes["node-1"] {
		t.Fatalf("reservation nodes = %v, want node-1", reservation.Nodes)
	}
}

func TestCloneSlurmSnapshotCopiesSlurmNodeSnapshot(t *testing.T) {
	updatedAt := time.Date(2026, 6, 7, 10, 15, 0, 0, time.UTC)
	reasonChangedAt := updatedAt.Add(-time.Hour)
	lastBusyAt := updatedAt.Add(-2 * time.Hour)
	cluster := NewClusterState("old-node")

	if err := cluster.CloneSlurmSnapshot([]SlurmNodeSnapshot{
		{
			NodeID:             "nvl72001",
			ScontrolState:      []string{"ALLOCATED", "DRAIN", "MAINTENANCE", "COMPLETING"},
			ActiveReservations: []string{"oos_triage_breakfix", "oos_val_screentest_failed_reservation"},
			Partitions:         []string{"batch", "debug"},
			Stale:              true,
			Reason:             "[A] Automation",
			ReasonChangedAt:    reasonChangedAt,
			UpdatedAt:          updatedAt,
			LastBusyAt:         lastBusyAt,
			Domain:             "rack-a",
			Rack:               "rack-a-leaf",
		},
		{
			NodeID:        "nvl72002",
			ScontrolState: []string{"MIXED", "DRAIN"},
		},
	}, nil); err != nil {
		t.Fatalf("CloneSlurmSnapshot failed: %v", err)
	}

	if got := cluster.ClusterID(); got != "simulated-cluster" {
		t.Fatalf("ClusterID = %q, want simulated-cluster (snapshot must not set it)", got)
	}
	if _, ok := cluster.GetNode("old-node"); ok {
		t.Fatal("old-node should not remain after cloning Slurm snapshot")
	}
	node, ok := cluster.GetNode("nvl72001")
	if !ok {
		t.Fatal("nvl72001 not found")
	}
	if node.SlurmState != SlurmAlloc {
		t.Fatalf("SlurmState = %q, want %q", node.SlurmState, SlurmAlloc)
	}
	for _, flag := range []SlurmFlag{SlurmFlagDrain, SlurmFlagMaint, SlurmFlag("COMPLETING")} {
		if !node.SlurmFlags[flag] {
			t.Fatalf("SlurmFlags = %v, want %s", node.SlurmFlags, flag)
		}
	}
	for _, reservation := range []string{"oos_triage_breakfix", "oos_val_screentest_failed_reservation"} {
		if !node.Reservations[reservation] {
			t.Fatalf("Reservations = %v, want %s", node.Reservations, reservation)
		}
		if _, ok := cluster.GetReservation(reservation); !ok {
			t.Fatalf("reservation %s not found in MCS cluster", reservation)
		}
	}
	if node.UpdatedAt != updatedAt || node.LastBusyAt != lastBusyAt || node.ReasonChangedAt != reasonChangedAt {
		t.Fatalf("timestamps not preserved: updated=%v lastBusy=%v reasonChanged=%v", node.UpdatedAt, node.LastBusyAt, node.ReasonChangedAt)
	}
	if node.DrainReason != "[A] Automation" {
		t.Fatalf("DrainReason = %q, want [A] Automation", node.DrainReason)
	}
	if mixed, _ := cluster.GetNode("nvl72002"); mixed.SlurmState != SlurmMixed || !mixed.SlurmFlags[SlurmFlagDrain] {
		t.Fatalf("nvl72002 SlurmState = %q, flags = %v, want mixed with DRAIN", mixed.SlurmState, mixed.SlurmFlags)
	}
	if domain, ok := cluster.GetDomainName("nvl72001"); !ok || domain != "rack-a" {
		t.Fatalf("GetDomainName(nvl72001) = %q, %v; want rack-a, true", domain, ok)
	}
	if rack, ok := cluster.GetRackName("nvl72001"); !ok || rack != "rack-a-leaf" {
		t.Fatalf("GetRackName(nvl72001) = %q, %v; want rack-a-leaf, true", rack, ok)
	}
}
