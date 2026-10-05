// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
)

func TestNodesToFacts_BasicProperties(t *testing.T) {
	nodes := []*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
	}

	facts := nodesToFacts(nodes)
	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}

	f := facts[0]
	if f.System != "noderegistry" {
		t.Errorf("expected system noderegistry, got %s", f.System)
	}
	if f.SystemKey != "serial-001" {
		t.Errorf("expected system key serial-001, got %s", f.SystemKey)
	}
	assertHasProp(t, f, "hostname", "dgx-001")
	assertHasProp(t, f, "datacenter_node_id", "serial-001")
	assertHasProp(t, f, "cluster_id", "cluster-a")
}

func TestNodesToFacts_SkipsEmptyDatacenterNodeID(t *testing.T) {
	facts := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "", ClusterID: "cluster-a", Hostname: "dgx-001"},
	})
	if len(facts) != 0 {
		t.Fatalf("expected 0 facts, got %d", len(facts))
	}
}

func TestNodesToFacts_SkipsEmptyHostname(t *testing.T) {
	facts := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: ""},
	})
	if len(facts) != 0 {
		t.Fatalf("expected 0 facts, got %d", len(facts))
	}
}

func TestNodesToFacts_OmitsClusterIDWhenEmpty(t *testing.T) {
	facts := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", Hostname: "dgx-001"},
	})
	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if findPropValue(facts[0], "cluster_id") != "" {
		t.Error("cluster_id should not be present when empty")
	}
}

func TestNodesToFacts_MultipleNodes(t *testing.T) {
	facts := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
		{DatacenterNodeID: "serial-002", ClusterID: "cluster-a", Hostname: "dgx-002"},
		{DatacenterNodeID: "", ClusterID: "cluster-a", Hostname: "dgx-003"},
	})
	if len(facts) != 2 {
		t.Fatalf("expected 2 facts (skip empty ID), got %d", len(facts))
	}
}

func TestSyncKnowledgeGraph_FactsPersistedToDB(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := t.Context()

	facts := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
		{DatacenterNodeID: "serial-002", ClusterID: "cluster-a", Hostname: "dgx-002"},
	})
	if _, err := kg.Insert(ctx, facts, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("failed to insert facts: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "noderegistry"})
	if err != nil {
		t.Fatalf("failed to query: %v", err)
	}

	found := map[string]*knowledge.Fact{}
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		found[fact.SystemKey] = fact
	}

	if len(found) != 2 {
		t.Fatalf("expected 2 facts, got %d", len(found))
	}
	assertHasProp(t, found["serial-001"], "hostname", "dgx-001")
	assertHasProp(t, found["serial-002"], "hostname", "dgx-002")
}

func TestSyncKnowledgeGraph_FullSnapshotClosesFacts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := t.Context()

	sync1 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
		{DatacenterNodeID: "serial-002", ClusterID: "cluster-a", Hostname: "dgx-002"},
	})
	if _, err := kg.Insert(ctx, sync1, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync1: %v", err)
	}

	sync2 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
	})
	if _, err := kg.Insert(ctx, sync2, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync2: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "noderegistry"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	var active []string
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		active = append(active, fact.SystemKey)
	}

	if len(active) != 1 || active[0] != "serial-001" {
		t.Fatalf("expected only serial-001 active, got %v", active)
	}
}

func TestSyncKnowledgeGraph_HostnameChangeCreatesNewVersion(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := t.Context()

	sync1 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-001"},
	})
	if _, err := kg.Insert(ctx, sync1, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync1: %v", err)
	}

	sync2 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-001", ClusterID: "cluster-a", Hostname: "dgx-099"},
	})
	if _, err := kg.Insert(ctx, sync2, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync2: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "noderegistry"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	var facts []*knowledge.Fact
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		facts = append(facts, fact)
	}

	if len(facts) != 1 {
		t.Fatalf("expected 1 active fact, got %d", len(facts))
	}
	assertHasProp(t, facts[0], "hostname", "dgx-099")
}

func TestSyncKnowledgeGraph_HardwareReplacementSameHostname(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := t.Context()

	// First sync: old hardware with hostname dgx-001
	sync1 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-old", ClusterID: "cluster-a", Hostname: "dgx-001"},
	})
	if _, err := kg.Insert(ctx, sync1, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync1: %v", err)
	}

	// Second sync: new hardware with the same hostname dgx-001
	sync2 := nodesToFacts([]*DatacenterNode{
		{DatacenterNodeID: "serial-new", ClusterID: "cluster-a", Hostname: "dgx-001"},
	})
	if _, err := kg.Insert(ctx, sync2, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("insert sync2: %v", err)
	}

	// Only the new hardware should be active
	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "noderegistry"})
	if err != nil {
		t.Fatalf("query: %v", err)
	}

	var active []*knowledge.Fact
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		active = append(active, fact)
	}

	if len(active) != 1 {
		t.Fatalf("expected 1 active fact, got %d", len(active))
	}
	if active[0].SystemKey != "serial-new" {
		t.Errorf("expected active fact to be serial-new, got %s", active[0].SystemKey)
	}
	assertHasProp(t, active[0], "hostname", "dgx-001")
}

// helpers

func findPropValue(f *knowledge.Fact, propType string) string {
	for _, p := range f.Properties {
		if p.Type == propType {
			return p.Value
		}
	}
	return ""
}

func assertHasProp(t *testing.T, f *knowledge.Fact, propType, expected string) {
	t.Helper()
	got := findPropValue(f, propType)
	if got != expected {
		t.Errorf("expected property %s=%q, got %q", propType, expected, got)
	}
}
