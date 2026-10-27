// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

func TestFindCurrentDatacenterNodeIDs_NilKG(t *testing.T) {
	result, err := findCurrentDatacenterNodeIDs(context.Background(), nil, findCurrentDatacenterNodeIDsArgs{
		Hostnames: []string{"dgx-001"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.HardwareInfo) != 0 {
		t.Fatalf("expected empty result for nil KG, got %d entries", len(result.HardwareInfo))
	}
}

func TestFindCurrentDatacenterNodeIDs_NoKGData(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)

	result, err := findCurrentDatacenterNodeIDs(context.Background(), kg, findCurrentDatacenterNodeIDsArgs{
		Hostnames: []string{"unknown-host"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.HardwareInfo) != 0 {
		t.Fatalf("expected empty result for unknown hostname, got %d entries", len(result.HardwareInfo))
	}
}

func TestFindCurrentDatacenterNodeIDs_SingleHardware(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := context.Background()

	// Insert a noderegistry fact for dgx-001 -> serial-001
	_, err := kg.Insert(ctx, []*knowledge.Fact{{
		System:    kgSystemNodeRegistry,
		SystemKey: "serial-001",
		Properties: []knowledge.Property{
			{Type: kgPropertyHostname, Value: "dgx-001"},
			{Type: "datacenter_node_id", Value: "serial-001"},
			{Type: "cluster_id", Value: "cluster-a"},
		},
	}}, knowledge.WithFullSnapshot())
	if err != nil {
		t.Fatalf("failed to insert KG fact: %v", err)
	}

	result, err := findCurrentDatacenterNodeIDs(ctx, kg, findCurrentDatacenterNodeIDsArgs{
		Hostnames: []string{"dgx-001"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.HardwareInfo) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(result.HardwareInfo))
	}
	hw := result.HardwareInfo["dgx-001"]
	if hw == nil {
		t.Fatal("expected entry for dgx-001")
	}
	if hw.DatacenterNodeID != "serial-001" {
		t.Errorf("expected datacenter_node_id serial-001, got %s", hw.DatacenterNodeID)
	}
}

func TestFindCurrentDatacenterNodeIDs_HardwareReplacement(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := context.Background()

	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

	// First hardware: serial-old owns dgx-001 starting at t1
	_, err := kg.Insert(ctx, []*knowledge.Fact{{
		System:    kgSystemNodeRegistry,
		SystemKey: "serial-old",
		Properties: []knowledge.Property{
			{Type: kgPropertyHostname, Value: "dgx-001"},
			{Type: "datacenter_node_id", Value: "serial-old"},
		},
	}}, knowledge.WithFullSnapshot(), knowledge.WithClock(func() time.Time { return t1 }))
	if err != nil {
		t.Fatalf("insert old hardware: %v", err)
	}

	// Second hardware: serial-new takes over dgx-001 at t2
	_, err = kg.Insert(ctx, []*knowledge.Fact{{
		System:    kgSystemNodeRegistry,
		SystemKey: "serial-new",
		Properties: []knowledge.Property{
			{Type: kgPropertyHostname, Value: "dgx-001"},
			{Type: "datacenter_node_id", Value: "serial-new"},
		},
	}}, knowledge.WithFullSnapshot(), knowledge.WithClock(func() time.Time { return t2 }))
	if err != nil {
		t.Fatalf("insert new hardware: %v", err)
	}

	result, err := findCurrentDatacenterNodeIDs(ctx, kg, findCurrentDatacenterNodeIDsArgs{
		Hostnames: []string{"dgx-001"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	hw := result.HardwareInfo["dgx-001"]
	if hw == nil {
		t.Fatal("expected entry for dgx-001")
	}
	if hw.DatacenterNodeID != "serial-new" {
		t.Errorf("expected current hardware serial-new, got %s", hw.DatacenterNodeID)
	}
}

func TestFindCurrentDatacenterNodeIDs_MultipleHostnames(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	ctx := context.Background()

	_, err := kg.Insert(ctx, []*knowledge.Fact{
		{
			System:    kgSystemNodeRegistry,
			SystemKey: "serial-001",
			Properties: []knowledge.Property{
				{Type: kgPropertyHostname, Value: "dgx-001"},
			},
		},
		{
			System:    kgSystemNodeRegistry,
			SystemKey: "serial-002",
			Properties: []knowledge.Property{
				{Type: kgPropertyHostname, Value: "dgx-002"},
			},
		},
	}, knowledge.WithFullSnapshot())
	if err != nil {
		t.Fatalf("insert: %v", err)
	}

	result, err := findCurrentDatacenterNodeIDs(ctx, kg, findCurrentDatacenterNodeIDsArgs{
		Hostnames: []string{"dgx-001", "dgx-002", "dgx-unknown"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result.HardwareInfo) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(result.HardwareInfo))
	}
	if result.HardwareInfo["dgx-001"] == nil || result.HardwareInfo["dgx-001"].DatacenterNodeID != "serial-001" {
		t.Errorf("dgx-001: expected serial-001, got %v", result.HardwareInfo["dgx-001"])
	}
	if result.HardwareInfo["dgx-002"] == nil || result.HardwareInfo["dgx-002"].DatacenterNodeID != "serial-002" {
		t.Errorf("dgx-002: expected serial-002, got %v", result.HardwareInfo["dgx-002"])
	}
	if result.HardwareInfo["dgx-unknown"] != nil {
		t.Errorf("dgx-unknown: expected nil, got %v", result.HardwareInfo["dgx-unknown"])
	}
}
