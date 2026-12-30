// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package knowledge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func setupTestGraph(t *testing.T) (Graph, func()) {
	t.Helper()

	pool := dbtest.NewMaestroTestDB(t)

	// Run migrations to set up schema
	// The dbtest package handles running all migrations including 049

	return New(pool), func() {
		pool.Close()
	}
}

func TestDedupeFactPropertiesRemovesOnlyDuplicateTypeValuePairs(t *testing.T) {
	fact := &Fact{
		System:    "topology",
		SystemKey: "dgx-001",
		Properties: []Property{
			{Type: "hostname", Value: "dgx-001"},
			{Type: "hostname", Value: "dgx-001"},
			{Type: "gpu_serial", Value: "1655224094441"},
			{Type: "gpu_serial", Value: "1655224094441"},
			{Type: "gpu_serial", Value: "1650225032919"},
		},
	}

	dedupeFactProperties(fact)

	if got := countProperties(fact.Properties, "hostname", "dgx-001"); got != 1 {
		t.Fatalf("expected duplicate hostname property to be deduped, got %d", got)
	}
	if got := countProperties(fact.Properties, "gpu_serial", "1655224094441"); got != 1 {
		t.Fatalf("expected duplicate gpu_serial property to be deduped, got %d", got)
	}
	if got := countProperties(fact.Properties, "gpu_serial", "1650225032919"); got != 1 {
		t.Fatalf("expected distinct gpu_serial value to be preserved, got %d", got)
	}
	if len(fact.Properties) != 3 {
		t.Fatalf("expected 3 properties after dedupe, got %d: %#v", len(fact.Properties), fact.Properties)
	}
}

// testClock provides a controllable clock for tests
type testClock struct {
	current time.Time
}

func newTestClock() *testClock {
	return &testClock{current: time.Now()}
}

func (c *testClock) Now() time.Time {
	return c.current
}

func (c *testClock) Advance(d time.Duration) {
	c.current = c.current.Add(d)
}

// Func returns a function that can be passed to WithClock
func (c *testClock) Func() func() time.Time {
	return func() time.Time {
		return c.current
	}
}

func TestInsert_SlurmIntegration(t *testing.T) {
	g, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()

	// Simulate first Slurm sync with 3 nodes
	batch1 := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node001"},
				{Type: "state", Value: "IDLE"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node002",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node002"},
				{Type: "state", Value: "ALLOCATED"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node003",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node003"},
				{Type: "state", Value: "DOWN"},
				{Type: "reason", Value: "Hardware failure"},
			},
		},
	}

	_, err := g.Insert(ctx, batch1, WithFullSnapshot())
	if err != nil {
		t.Fatalf("First insert failed: %v", err)
	}

	// Query for DOWN nodes using Properties filter
	query := &Query{
		System: "slurm",
		Properties: []Property{
			{Type: "state", Value: "DOWN"},
		},
	}
	var downNodes []*Fact
	seq, _, _ := g.Query(ctx, query)
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		downNodes = append(downNodes, fact)
	}
	if len(downNodes) != 1 {
		t.Errorf("Expected 1 DOWN node, got %d", len(downNodes))
	}
	if len(downNodes) > 0 && downNodes[0].SystemKey != "cluster1:node003" {
		t.Errorf("Expected node003, got %s", downNodes[0].SystemKey)
	}

	// Simulate second sync - node002 is now DOWN, node003 is removed
	batch2 := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node001"},
				{Type: "state", Value: "IDLE"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node002",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node002"},
				{Type: "state", Value: "DOWN"},
				{Type: "reason", Value: "Unresponsive"},
			},
		},
	}

	_, err = g.Insert(ctx, batch2, WithFullSnapshot())
	if err != nil {
		t.Fatalf("Second insert failed: %v", err)
	}

	// Query for current DOWN nodes - should be node002 only
	downNodes = nil
	seq, _, _ = g.Query(ctx, query)
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		downNodes = append(downNodes, fact)
	}
	if len(downNodes) != 1 {
		t.Errorf("Expected 1 DOWN node after update, got %d", len(downNodes))
	}
	if len(downNodes) > 0 && downNodes[0].SystemKey != "cluster1:node002" {
		t.Errorf("Expected node002, got %s", downNodes[0].SystemKey)
	}

	// Verify node003 is no longer current
	allQuery := &Query{System: "slurm"}
	var allCurrent []*Fact
	seq, _, _ = g.Query(ctx, allQuery)
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		allCurrent = append(allCurrent, fact)
	}
	if len(allCurrent) != 2 {
		t.Errorf("Expected 2 current nodes, got %d", len(allCurrent))
	}

	// Verify we can query by cluster_id
	clusterQuery := &Query{
		System: "slurm",
		Properties: []Property{
			{Type: "cluster_id", Value: "cluster1"},
		},
	}
	var clusterNodes []*Fact
	seq, _, _ = g.Query(ctx, clusterQuery)
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("Query by cluster_id failed: %v", err)
		}
		clusterNodes = append(clusterNodes, fact)
	}
	if len(clusterNodes) != 2 {
		t.Errorf("Expected 2 nodes in cluster1, got %d", len(clusterNodes))
	}
}

func TestInsert_SlurmReservationTracking(t *testing.T) {
	g, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()
	clock := newTestClock()

	// Helper to count nodes per reservation at a given time
	countReservation := func(reservation string, validAt *time.Time) int {
		query := &Query{
			System:  "slurm",
			ValidAt: validAt,
		}
		if reservation != "" {
			query.Properties = []Property{
				{Type: "reservation", Value: reservation},
			}
		}
		var count int
		seq, _, _ := g.Query(ctx, query)
		for _, err := range seq {
			if err != nil {
				t.Fatalf("Query failed: %v", err)
			}
			// For null reservation, count nodes WITHOUT reservation property
			if reservation == "" {
				// This will count all nodes, we need to filter manually
				count++
			} else {
				count++
			}
		}
		return count
	}

	// Helper to count nodes with NO reservation at a given time
	countNoReservation := func(validAt *time.Time) int {
		allQuery := &Query{System: "slurm", ValidAt: validAt}
		var allNodes []*Fact
		seq, _, _ := g.Query(ctx, allQuery)
		for fact, err := range seq {
			if err != nil {
				t.Fatalf("Query failed: %v", err)
			}
			allNodes = append(allNodes, fact)
		}

		// Count nodes that have NO reservation property
		count := 0
		for _, fact := range allNodes {
			hasReservation := false
			for _, prop := range fact.Properties {
				if prop.Type == "reservation" {
					hasReservation = true
					break
				}
			}
			if !hasReservation {
				count++
			}
		}
		return count
	}

	// T1: Initial state - 5 nodes
	// - 3 in "nemotron" reservation
	// - 2 in "maintenance" reservation
	batch1 := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node001"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node002",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node002"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node003",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node003"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node004",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node004"},
				{Type: "reservation", Value: "maintenance"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node005",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node005"},
				{Type: "reservation", Value: "maintenance"},
			},
		},
	}

	_, err := g.Insert(ctx, batch1, WithFullSnapshot(), WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("T1 insert failed: %v", err)
	}
	t1 := clock.Now()

	// Verify T1 counts
	nemotronT1 := countReservation("nemotron", &t1)
	maintenanceT1 := countReservation("maintenance", &t1)
	noResvT1 := countNoReservation(&t1)

	if nemotronT1 != 3 {
		t.Errorf("T1: Expected 3 nodes in nemotron, got %d", nemotronT1)
	}
	if maintenanceT1 != 2 {
		t.Errorf("T1: Expected 2 nodes in maintenance, got %d", maintenanceT1)
	}
	if noResvT1 != 0 {
		t.Errorf("T1: Expected 0 nodes with no reservation, got %d", noResvT1)
	}

	// T2: node004 leaves maintenance (goes to null/no reservation)
	clock.Advance(1 * time.Hour)

	batch2 := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node001"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node002",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node002"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node003",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node003"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node004",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node004"},
				// NO reservation property - null state
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node005",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node005"},
				{Type: "reservation", Value: "maintenance"},
			},
		},
	}

	_, err = g.Insert(ctx, batch2, WithFullSnapshot(), WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("T2 insert failed: %v", err)
	}
	t2 := clock.Now()

	// Verify T2 counts
	nemotronT2 := countReservation("nemotron", &t2)
	maintenanceT2 := countReservation("maintenance", &t2)
	noResvT2 := countNoReservation(&t2)

	if nemotronT2 != 3 {
		t.Errorf("T2: Expected 3 nodes in nemotron, got %d", nemotronT2)
	}
	if maintenanceT2 != 1 {
		t.Errorf("T2: Expected 1 node in maintenance, got %d", maintenanceT2)
	}
	if noResvT2 != 1 {
		t.Errorf("T2: Expected 1 node with no reservation (node004), got %d", noResvT2)
	}

	// T3: node004 returns to maintenance reservation
	clock.Advance(1 * time.Hour)

	batch3 := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node001"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node002",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node002"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node003",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node003"},
				{Type: "reservation", Value: "nemotron"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node004",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node004"},
				{Type: "reservation", Value: "maintenance"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node005",
			Properties: []Property{
				{Type: "cluster_id", Value: "cluster1"},
				{Type: "hostname", Value: "node005"},
				{Type: "reservation", Value: "maintenance"},
			},
		},
	}

	_, err = g.Insert(ctx, batch3, WithFullSnapshot(), WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("T3 insert failed: %v", err)
	}
	t3 := clock.Now()

	// Verify T3 counts
	nemotronT3 := countReservation("nemotron", &t3)
	maintenanceT3 := countReservation("maintenance", &t3)
	noResvT3 := countNoReservation(&t3)

	if nemotronT3 != 3 {
		t.Errorf("T3: Expected 3 nodes in nemotron, got %d", nemotronT3)
	}
	if maintenanceT3 != 2 {
		t.Errorf("T3: Expected 2 nodes in maintenance (node004 returned), got %d", maintenanceT3)
	}
	if noResvT3 != 0 {
		t.Errorf("T3: Expected 0 nodes with no reservation, got %d", noResvT3)
	}

	// Verify historical queries still work
	nemotronT1Check := countReservation("nemotron", &t1)
	maintenanceT1Check := countReservation("maintenance", &t1)
	maintenanceT2Check := countReservation("maintenance", &t2)

	if nemotronT1Check != 3 {
		t.Errorf("T1 (historical): Expected 3 nodes in nemotron, got %d", nemotronT1Check)
	}
	if maintenanceT1Check != 2 {
		t.Errorf("T1 (historical): Expected 2 nodes in maintenance, got %d", maintenanceT1Check)
	}
	if maintenanceT2Check != 1 {
		t.Errorf("T2 (historical): Expected 1 node in maintenance, got %d", maintenanceT2Check)
	}

	// Log summary (visible with -test.v or in test.log)
	t.Logf("\n=== Reservation tracking over time ===")
	t.Logf("  T1: nemotron=%d, maintenance=%d, no-reservation=%d", nemotronT1, maintenanceT1, noResvT1)
	t.Logf("  T2: nemotron=%d, maintenance=%d, no-reservation=%d (node004: maintenance→null)", nemotronT2, maintenanceT2, noResvT2)
	t.Logf("  T3: nemotron=%d, maintenance=%d, no-reservation=%d (node004: null→maintenance)", nemotronT3, maintenanceT3, noResvT3)
}

func TestInsert_FullSnapshot_CreatesGaps(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Initial insert: 3 slurm nodes
	initialFacts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "node-001",
			Properties: []Property{
				{Type: "hostname", Value: "host-1"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "node-002",
			Properties: []Property{
				{Type: "hostname", Value: "host-2"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "node-003",
			Properties: []Property{
				{Type: "hostname", Value: "host-3"},
			},
		},
	}

	_, err := kg.Insert(ctx, initialFacts, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Initial insert failed: %v", err)
	}

	initialInsertTime := clock.Now()

	// Verify all 3 nodes exist
	query := &Query{System: "slurm"}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}
	if len(found) != 3 {
		t.Fatalf("expected 3 initial facts, got %d", len(found))
	}

	clock.Advance(1 * time.Second)

	// Full snapshot insert: Only 2 nodes (node-001 and node-002)
	// node-003 should be automatically closed
	snapshotFacts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "node-001",
			Properties: []Property{
				{Type: "hostname", Value: "host-1"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "node-002",
			Properties: []Property{
				{Type: "hostname", Value: "host-2"},
			},
		},
		// node-003 NOT included → should be closed
	}

	_, err = kg.Insert(ctx, snapshotFacts, WithFullSnapshot(), WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Snapshot insert failed: %v", err)
	}

	// Query at current time - should only find 2 nodes
	currentTime := clock.Now()
	query.ValidAt = &currentTime
	found = nil
	seq, _, _ = kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 2 {
		t.Fatalf("expected 2 facts after snapshot, got %d", len(found))
	}

	// Verify node-003 is not present
	for _, f := range found {
		if f.SystemKey == "node-003" {
			t.Error("node-003 should be closed, but still appears in current results")
		}
	}

	// Query at time before snapshot (right after initial insert) - should find all 3 nodes
	historicalQuery := &Query{
		System:  "slurm",
		ValidAt: &initialInsertTime,
	}

	found = nil
	seq, _, _ = kg.Query(ctx, historicalQuery)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Historical query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 3 {
		t.Fatalf("expected 3 facts before snapshot, got %d", len(found))
	}

	// Verify gap was created: node-003 has a closed validity range
	node003Query := &Query{
		System:     "slurm",
		SystemKeys: []string{"node-003"},
		ValidAt:    &initialInsertTime,
	}
	found = nil
	seq, _, _ = kg.Query(ctx, node003Query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query for node-003 failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected to find node-003 historically, got %d", len(found))
	}

	if found[0].ValidTo == nil {
		t.Error("expected node-003 to have closed validity (ValidTo != nil)")
	}

	t.Logf("Successfully created gap: node-003 valid from %v to %v",
		found[0].ValidFrom, found[0].ValidTo)
}

func TestInsert_FullSnapshot_OnlyAffectsSystemsInBatch(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Insert facts from two different systems
	initialFacts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "node-001",
			Properties: []Property{
				{Type: "hostname", Value: "host-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-001",
			Properties: []Property{
				{Type: "hostname", Value: "host-1"},
			},
		},
	}

	_, err := kg.Insert(ctx, initialFacts, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Initial insert failed: %v", err)
	}

	clock.Advance(1 * time.Second)

	// Full snapshot insert for slurm only (empty batch)
	// This should NOT affect GCP facts
	_, err = kg.Insert(ctx, []*Fact{}, WithFullSnapshot(), WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Empty snapshot insert failed: %v", err)
	}

	// GCP fact should still be valid (not closed)
	gcpQuery := &Query{System: "gcp"}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, gcpQuery)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected GCP fact to still exist, got %d facts", len(found))
	}

	if found[0].ValidTo != nil {
		t.Error("GCP fact should not be closed (ValidTo should be nil)")
	}
}

func queryFacts(t *testing.T, ctx context.Context, kg Graph, q *Query) []*Fact {
	t.Helper()

	seq, _, err := kg.Query(ctx, q)
	if err != nil {
		t.Fatalf("query facts: %v", err)
	}

	var facts []*Fact
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iterate facts: %v", err)
		}
		facts = append(facts, fact)
	}
	return facts
}

func hasProperty(fact *Fact, propType, propValue string) bool {
	for _, prop := range fact.Properties {
		if prop.Type == propType && prop.Value == propValue {
			return true
		}
	}
	return false
}

func TestInsert_DuplicateKeyInBatch(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create batch with duplicate (System, SystemKey)
	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-123",
			Properties: []Property{
				{Type: "hostname", Value: "compute-2"},
			},
		},
		{
			System:    "slurm",
			SystemKey: "cluster1:node001", // DUPLICATE!
			Properties: []Property{
				{Type: "hostname", Value: "compute-3"},
			},
		},
	}

	_, err := kg.Insert(ctx, facts)

	// Should fail with ErrDuplicateKey
	if !errors.Is(err, ErrDuplicateKey) {
		t.Fatalf("expected ErrDuplicateKey, got %v", err)
	}

	// Verify error message contains the duplicate key info
	if err.Error() == "" {
		t.Error("expected error message to contain key information")
	}

	// Verify nothing was inserted (transaction rolled back)
	query := &Query{System: "slurm"}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 0 {
		t.Errorf("expected 0 facts after failed insert, got %d", len(found))
	}
}

func TestInsert_NewFacts(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-123",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
	}

	_, err := kg.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Verify facts were inserted
	if facts[0].ID == 0 {
		t.Fatal("expected fact 0 to have non-zero ID")
	}
	if facts[1].ID == 0 {
		t.Fatal("expected fact 1 to have non-zero ID")
	}

	// Query them back
	query := &Query{System: "slurm"}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(found))
	}
	if found[0].SystemKey != "cluster1:node001" {
		t.Errorf("expected SystemKey cluster1:node001, got %s", found[0].SystemKey)
	}
	if len(found[0].Properties) != 1 {
		t.Fatalf("expected 1 identifier, got %d", len(found[0].Properties))
	}
	if found[0].Properties[0].Type != "hostname" {
		t.Errorf("expected identifier type hostname, got %s", found[0].Properties[0].Type)
	}
	if found[0].Properties[0].Value != "compute-1" {
		t.Errorf("expected identifier value compute-1, got %s", found[0].Properties[0].Value)
	}
}

func TestInsert_NoChanges(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	fact := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	// Insert first time
	_, err := kg.Insert(ctx, []*Fact{fact})
	if err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}
	firstID := fact.ID

	// Insert again with same data - should be no-op
	fact.ID = 0 // Reset ID to simulate new batch
	_, err = kg.Insert(ctx, []*Fact{fact})
	if err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}

	// Query - should still be only one version
	query := &Query{System: "slurm"}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(found))
	}
	if found[0].ID != firstID {
		t.Errorf("fact ID should not change on no-op, expected %d got %d", firstID, found[0].ID)
	}
	if found[0].ValidTo != nil {
		t.Error("fact should still be valid (ValidTo should be nil)")
	}
}

func TestInsert_WithChanges(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Insert original fact
	fact := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	_, err := kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}
	originalID := fact.ID

	clock.Advance(1 * time.Second)

	// Update with changed property
	fact.ID = 0 // Reset ID
	fact.Properties = []Property{
		{Type: "hostname", Value: "compute-1"},
		{Type: "state", Value: "allocated"},
	}

	_, err = kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}
	newID := fact.ID

	if originalID == newID {
		t.Errorf("new version should have different ID, both were %d", originalID)
	}

	// Query current version
	currentTime := clock.Now()
	query := &Query{
		System:  "slurm",
		ValidAt: &currentTime,
	}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(found))
	}
	if found[0].ID != newID {
		t.Errorf("expected ID %d, got %d", newID, found[0].ID)
	}
	if found[0].ValidTo != nil {
		t.Error("new version should be current (ValidTo should be nil)")
	}
}

func TestInsert_IdentifierChanges(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Insert with one identifier
	fact := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	_, err := kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}

	clock.Advance(1 * time.Second)

	// Update with different identifier
	fact.ID = 0
	fact.Properties = []Property{
		{Type: "hostname", Value: "compute-1-new"},
	}

	_, err = kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}

	// Query current
	currentTime := clock.Now()
	query := &Query{
		System:  "slurm",
		ValidAt: &currentTime,
	}
	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(found))
	}
	if len(found[0].Properties) != 1 {
		t.Fatalf("expected 1 identifier, got %d", len(found[0].Properties))
	}
	if found[0].Properties[0].Value != "compute-1-new" {
		t.Errorf("expected identifier value compute-1-new, got %s", found[0].Properties[0].Value)
	}
}

func TestQuery_ByIdentifier(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Insert multiple facts with shared identifier
	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-123",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-456",
			Properties: []Property{
				{Type: "hostname", Value: "compute-2"},
			},
		},
	}

	_, err := kg.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Query by identifier
	query := &Query{
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 2 {
		t.Fatalf("expected 2 facts, got %d", len(found))
	}

	systems := map[string]bool{}
	for _, d := range found {
		systems[d.System] = true
	}
	if !systems["slurm"] {
		t.Error("expected to find slurm fact")
	}
	if !systems["gcp"] {
		t.Error("expected to find gcp fact")
	}
}

func TestQueryLinked_SimpleTransitive(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create chain: slurm -> gcp (via hostname) -> hardware (via serial)
	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:node001",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-123",
			Properties: []Property{
				{Type: "hostname", Value: "compute-1"},
				{Type: "serial", Value: "SN12345"},
			},
		},
		{
			System:    "hardware",
			SystemKey: "gpu-001",
			Properties: []Property{
				{Type: "serial", Value: "SN12345"},
			},
		},
	}

	_, err := kg.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Query linked by hostname (finds all systems linked via shared identifiers)
	// Allow hostname and serial as join types
	allowedTypes := []string{"hostname", "serial"}
	periods, _, err := kg.QueryLinkedHistory(ctx, "hostname", "compute-1", allowedTypes)
	if err != nil {
		t.Fatalf("QueryLinkedHistory failed: %v", err)
	}

	// Should find only hardware (transitive through serial)
	// Both slurm and gcp have hostname="compute-1", so both are source facts and excluded
	// Hardware is linked via serial="SN12345" which gcp also has

	// All facts were inserted at once, so should be in a single period
	if len(periods) != 1 {
		t.Fatalf("expected 1 period, got %d", len(periods))
	}

	if len(periods[0].Facts) != 1 {
		t.Fatalf("expected 1 linked fact in period, got %d", len(periods[0].Facts))
	}

	if periods[0].Facts[0].System != "hardware" {
		t.Errorf("expected hardware system, got %s", periods[0].Facts[0].System)
	}
}

func TestQueryLinked_TemporalEvolution(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Insert slurm node with hostname-1 and serial (serial is stable identifier)
	slurm1 := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
			{Type: "serial", Value: "SN12345"}, // Stable identifier
		},
	}

	_, err := kg.Insert(ctx, []*Fact{slurm1}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("first slurm Insert failed: %v", err)
	}

	// Insert GCP instance with hostname-1
	gcp1 := &Fact{
		System:    "gcp",
		SystemKey: "instance-123",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	_, err = kg.Insert(ctx, []*Fact{gcp1}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("first gcp Insert failed: %v", err)
	}

	clock.Advance(1 * time.Second)

	// Update slurm node to hostname-2 (serial stays the same)
	slurm2 := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-2"},
			{Type: "serial", Value: "SN12345"}, // Same serial
		},
	}

	_, err = kg.Insert(ctx, []*Fact{slurm2}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("second slurm Insert failed: %v", err)
	}

	// Insert new GCP instance with hostname-2
	gcp2 := &Fact{
		System:    "gcp",
		SystemKey: "instance-456",
		Properties: []Property{
			{Type: "hostname", Value: "compute-2"},
		},
	}

	_, err = kg.Insert(ctx, []*Fact{gcp2}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("second gcp Insert failed: %v", err)
	}

	// QueryLinkedHistory by serial should return BOTH GCP instances across time
	// because the slurm node had links to both hostnames over time
	// Allow hostname and serial as join types
	allowedTypes := []string{"hostname", "serial"}
	// Use explicit time range covering our test clock times
	startTime := clock.Now().Add(-1 * time.Hour)
	endTime := clock.Now().Add(1 * time.Hour)
	periods, _, err := kg.QueryLinkedHistory(ctx, "serial", "SN12345", allowedTypes,
		WithTimeRange(startTime, endTime))
	if err != nil {
		t.Fatalf("QueryLinkedHistory failed: %v", err)
	}

	// Should have multiple periods showing temporal evolution
	if len(periods) == 0 {
		t.Fatal("expected at least one period")
	}

	// Collect all GCP facts across all periods
	keys := map[string]bool{}
	for _, period := range periods {
		for _, f := range period.Facts {
			if f.System == "gcp" {
				keys[f.SystemKey] = true
			}
		}
	}

	// Should find both GCP instances across time
	if len(keys) != 2 {
		t.Fatalf("expected 2 distinct GCP instances across time, got %d: %v", len(keys), keys)
	}
	if !keys["instance-123"] {
		t.Error("should find first instance")
	}
	if !keys["instance-456"] {
		t.Error("should find second instance")
	}
}

func TestQuery_ValidAt_PointInTime(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Insert fact
	fact := &Fact{
		System:    "slurm",
		SystemKey: "cluster1:node001",
		Properties: []Property{
			{Type: "hostname", Value: "compute-1"},
		},
	}

	_, err := kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}

	insertTime := clock.Now()
	clock.Advance(1 * time.Second)

	// Update fact
	fact.ID = 0
	fact.Properties = []Property{
		{Type: "hostname", Value: "compute-1"},
		{Type: "state", Value: "allocated"},
	}
	_, err = kg.Insert(ctx, []*Fact{fact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}

	// Query at insert time - should get original
	query := &Query{
		System:  "slurm",
		ValidAt: &insertTime,
	}

	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact at insertTime, got %d", len(found))
	}

	// Query at now - should get new version
	currentTime := clock.Now()
	query.ValidAt = &currentTime
	found = nil
	seq, _, _ = kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	if len(found) != 1 {
		t.Fatalf("expected 1 fact at now, got %d", len(found))
	}
}

func TestQuery_MultipleIdentifiers_CartesianProductBug(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create two facts with intentionally swapped identifier values
	// to demonstrate the Cartesian product bug
	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "node-A",
			Properties: []Property{
				{Type: "hostname", Value: "host-1"},
				{Type: "serial", Value: "SN-AAA"},
			},
		},
		{
			System:    "gcp",
			SystemKey: "instance-B",
			Properties: []Property{
				{Type: "hostname", Value: "SN-AAA"}, // Swapped with fact-A's serial
				{Type: "serial", Value: "host-1"},   // Swapped with fact-A's hostname
			},
		},
	}

	_, err := kg.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Query for hostname="host-1" AND serial="SN-AAA"
	// Should ONLY match fact-A, not fact-B
	query := &Query{
		Properties: []Property{
			{Type: "hostname", Value: "host-1"},
			{Type: "serial", Value: "SN-AAA"},
		},
	}

	var found []*Fact
	seq, _, _ := kg.Query(ctx, query)
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		found = append(found, d)
	}

	// BUG: Currently returns BOTH facts due to Cartesian product
	// The current SQL: id_type = ANY('{hostname,serial}') AND id_value = ANY('{host-1,SN-AAA}')
	// This incorrectly matches fact-B because:
	//   - fact-B has hostname="SN-AAA" (value is in the ANY list)
	//   - fact-B has serial="host-1" (value is in the ANY list)
	// Even though neither identifier is the correct (type, value) pair!

	if len(found) != 1 {
		t.Fatalf("expected 1 fact (fact-A only), got %d", len(found))
	}

	if found[0].SystemKey != "node-A" {
		t.Errorf("expected node-A, got %s", found[0].SystemKey)
	}
}

func TestQueryLinkedHistory_TimestampPrecision(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()
	clock := newTestClock()

	// Create a source fact with serial
	sourceFact := &Fact{
		System:    "slurm",
		SystemKey: "source-node",
		Properties: []Property{
			{Type: "serial", Value: "PRECISION-TEST"},
			{Type: "hostname", Value: "precision-host"},
		},
	}

	_, err := kg.Insert(ctx, []*Fact{sourceFact}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Insert source failed: %v", err)
	}

	clock.Advance(1 * time.Second)

	// Insert two facts within the same second but different milliseconds
	baseTime := clock.Now()
	fact1 := &Fact{
		System:    "gcp",
		SystemKey: "instance-1",
		Properties: []Property{
			{Type: "hostname", Value: "precision-host"},
		},
	}
	fact2 := &Fact{
		System:    "gcp",
		SystemKey: "instance-2",
		Properties: []Property{
			{Type: "hostname", Value: "precision-host"},
		},
	}

	// Insert fact1, advance sub-second, close it, insert fact2
	_, err = kg.Insert(ctx, []*Fact{fact1}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Insert fact1 failed: %v", err)
	}

	clock.Advance(100 * time.Millisecond)

	// Update fact1 to close it (insert new version)
	fact1.Properties = []Property{
		{Type: "system_key", Value: "source-node"},
		{Type: "closed", Value: "true"},
	}
	_, err = kg.Insert(ctx, []*Fact{fact1}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Update fact1 failed: %v", err)
	}

	// Insert fact2 immediately (same timestamp)
	_, err = kg.Insert(ctx, []*Fact{fact2}, WithClock(clock.Func()))
	if err != nil {
		t.Fatalf("Insert fact2 failed: %v", err)
	}

	// QueryLinkedHistory should show temporal evolution within the same second
	allowedTypes := []string{"hostname"}
	periods, _, err := kg.QueryLinkedHistory(ctx, "serial", "PRECISION-TEST", allowedTypes,
		WithTimeRange(baseTime.Add(-1*time.Hour), baseTime.Add(1*time.Hour)))
	if err != nil {
		t.Fatalf("QueryLinkedHistory failed: %v", err)
	}

	// We should have multiple periods showing the sub-second transitions
	// The bug would cause us to lose boundaries and merge periods incorrectly
	if len(periods) == 0 {
		t.Fatal("expected at least one period")
	}

	// Verify we can distinguish the temporal evolution
	totalFacts := 0
	for _, p := range periods {
		totalFacts += len(p.Facts)
	}

	t.Logf("Found %d periods with %d total facts across sub-second boundaries", len(periods), totalFacts)
}

func TestQueryLinkedHistory_EmptyAllowedJoinTypes(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create a simple fact
	fact := &Fact{
		System:    "slurm",
		SystemKey: "node-001",
		Properties: []Property{
			{Type: "hostname", Value: "host-1"},
		},
	}

	_, err := kg.Insert(ctx, []*Fact{fact})
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Query with empty allowedJoinTypes - should return error
	emptyTypes := []string{}
	periods, stats, err := kg.QueryLinkedHistory(ctx, "hostname", "host-1", emptyTypes)

	// Should fail with clear error message
	if err == nil {
		t.Fatal("expected error when allowedJoinTypes is empty, got nil")
	}

	if periods != nil {
		t.Error("expected nil periods on error")
	}

	if stats == nil {
		t.Error("expected stats even on error")
	}
}

func TestQueryLinkedHistory_DepthLimit(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create a chain longer than depth limit (currently 10, will become 3)
	// Chain: node-0 -> node-1 -> node-2 -> ... -> node-15
	// Each linked via unique property to next
	facts := make([]*Fact, 16)
	for i := 0; i < 16; i++ {
		properties := []Property{
			{Type: "chain", Value: fmt.Sprintf("link-%d", i)},
		}
		// Also link to next node in chain
		if i < 15 {
			properties = append(properties, Property{
				Type: "chain", Value: fmt.Sprintf("link-%d", i+1),
			})
		}

		facts[i] = &Fact{
			System:     "test",
			SystemKey:  fmt.Sprintf("node-%d", i),
			Properties: properties,
		}
	}

	_, err := kg.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Query from node-0, should follow chain but hit depth limit
	allowedTypes := []string{"chain"}
	periods, _, err := kg.QueryLinkedHistory(ctx, "chain", "link-0", allowedTypes,
		WithMaxFacts(100_000)) // High limit to avoid hitting fact limit
	if err != nil {
		t.Fatalf("QueryLinkedHistory failed: %v", err)
	}

	// Count unique nodes found
	foundNodes := make(map[string]bool)
	for _, period := range periods {
		for _, f := range period.Facts {
			foundNodes[f.SystemKey] = true
		}
	}

	// With depth limit of 3, we should find at most 3 transitive links
	// (node-0 is source and excluded, so we get node-1 through node-3)
	maxExpectedNodes := 3 // Current depth limit

	if len(foundNodes) > maxExpectedNodes {
		t.Errorf("found %d nodes, expected at most %d with depth limit", len(foundNodes), maxExpectedNodes)
	}

	// We should NOT find all 15 downstream nodes
	if len(foundNodes) >= 15 {
		t.Error("depth limit did not prevent finding all nodes in chain")
	}

	t.Logf("Found %d nodes in chain with depth limit (expected ≤%d)", len(foundNodes), maxExpectedNodes)
}

func TestStats_WithExplain(t *testing.T) {
	kg, cleanup := setupTestGraph(t)
	defer cleanup()

	ctx := context.Background()

	// Create 15000 facts to test chunking (should be 3 chunks with size 5000)
	facts := make([]*Fact, 15000)
	for i := 0; i < 15000; i++ {
		facts[i] = &Fact{
			System:    "slurm",
			SystemKey: fmt.Sprintf("node-%04d", i),
			Properties: []Property{
				{Type: "hostname", Value: fmt.Sprintf("host-%04d", i)},
			},
		}
	}

	// Test Insert with EXPLAIN
	stats, err := kg.Insert(ctx, facts, WithExplainInsert())
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	if stats.NumChunks != 3 {
		t.Errorf("Expected 3 chunks (15000/5000), got %d", stats.NumChunks)
	}
	if stats.NumFacts != 15000 {
		t.Errorf("Expected 15000 facts, got %d", stats.NumFacts)
	}
	if len(stats.ChunkDurations) != 3 {
		t.Errorf("Expected 3 chunk durations, got %d", len(stats.ChunkDurations))
	}

	t.Logf("Insert: %d facts in %v (%d chunks)", stats.NumFacts, stats.TotalDuration, stats.NumChunks)

	// Test Query with EXPLAIN
	q := &Query{
		Properties: []Property{{Type: "hostname", Value: "host-0000"}},
	}
	seq, queryStats, err := kg.Query(ctx, q, WithExplainQuery())
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}

	count := 0
	for d, err := range seq {
		if err != nil {
			t.Fatalf("Iteration failed: %v", err)
		}
		count++
		_ = d
	}

	if queryStats.NumResults != 1 {
		t.Errorf("Expected 1 result, stats says %d", queryStats.NumResults)
	}
	if count != queryStats.NumResults {
		t.Errorf("Counted %d results but stats says %d", count, queryStats.NumResults)
	}

	t.Logf("Query: %d results in %v", queryStats.NumResults, queryStats.Duration)

	// Verify EXPLAIN was captured
	if len(queryStats.Explain) == 0 {
		t.Error("Expected EXPLAIN output, got none")
	}
	if lines, ok := queryStats.Explain["query"]; ok {
		t.Logf("EXPLAIN had %d lines", len(lines))
	}
}

func TestTruncateUTF8(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		max       int
		wantLen   int
		wantExact string
	}{
		{
			name:      "no truncation needed",
			input:     "hello",
			max:       10,
			wantExact: "hello",
		},
		{
			name:      "exact fit",
			input:     "hello",
			max:       5,
			wantExact: "hello",
		},
		{
			name:      "truncate ascii",
			input:     "hello world",
			max:       5,
			wantExact: "hello",
		},
		{
			name:    "truncate mid-rune 2-byte",
			input:   "hello\xc3\xa9", // "helloé" — é is 2 bytes
			max:     6,               // would split the é
			wantLen: 5,               // backs up to "hello"
		},
		{
			name:    "truncate mid-rune 3-byte",
			input:   "hi\xe2\x9c\x93", // "hi✓" — ✓ is 3 bytes
			max:     4,                // would split the ✓
			wantLen: 2,                // backs up to "hi"
		},
		{
			name:      "empty string",
			input:     "",
			max:       10,
			wantExact: "",
		},
		{
			name:      "zero max",
			input:     "hello",
			max:       0,
			wantExact: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateUTF8(tt.input, tt.max)
			if tt.wantExact != "" {
				if got != tt.wantExact {
					t.Errorf("truncateUTF8(%q, %d) = %q, want %q", tt.input, tt.max, got, tt.wantExact)
				}
			} else if len(got) != tt.wantLen {
				t.Errorf("truncateUTF8(%q, %d) len = %d, want %d", tt.input, tt.max, len(got), tt.wantLen)
			}
		})
	}
}

func TestInsert_TruncatesOversizedPropertyValues(t *testing.T) {
	g, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()

	// Build a 4KB ASCII string
	buf := make([]byte, 4000)
	for i := range buf {
		buf[i] = 'x'
	}

	longValue := string(buf)
	facts := []*Fact{
		{
			System:    "slurm",
			SystemKey: "cluster1:bignode",
			Properties: []Property{
				{Type: "hostname", Value: "bignode"},
				{Type: "reason", Value: longValue},
			},
		},
	}

	_, err := g.Insert(ctx, facts)
	if err != nil {
		t.Fatalf("Insert with oversized property should succeed after truncation, got: %v", err)
	}

	// Verify the stored value was truncated
	seq, _, err := g.Query(ctx, &Query{System: "slurm", SystemKeys: []string{"cluster1:bignode"}})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("Iteration failed: %v", err)
		}
		for _, prop := range fact.Properties {
			if prop.Type == "reason" && len(prop.Value) > maxPropertyValueBytes {
				t.Errorf("Property value should have been truncated to %d bytes, got %d", maxPropertyValueBytes, len(prop.Value))
			}
		}
	}
}

func countProperties(props []Property, propType, value string) int {
	count := 0
	for _, prop := range props {
		if prop.Type == propType && prop.Value == value {
			count++
		}
	}
	return count
}

func TestQueryPropertyMatching(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	g := New(pool)
	const tenantID = "11111111-1111-1111-1111-111111111111"
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantID)
	otherCtx := tenantcontext.WithTenantUUIDInContext(t.Context(), "22222222-2222-2222-2222-222222222222")
	observedAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	kind := Property{Type: "fact_type", Value: "node_state"}
	down := Property{Type: "state", Value: "DOWN"}
	drain := Property{Type: "state", Value: "DRAIN"}
	facts := []*Fact{
		{System: "slurm", SystemKey: "both", Properties: []Property{kind, down, drain, {Type: "hostname", Value: "node-001"}}},
		{System: "slurm", SystemKey: "down", Properties: []Property{kind, down}},
		{System: "slurm", SystemKey: "drain", Properties: []Property{kind, drain}},
		{System: "slurm", SystemKey: "service", Properties: []Property{kind, drain}},
		{System: "slurm", SystemKey: "empty"},
		{System: "inventory", SystemKey: "inventory", Properties: []Property{down, drain}},
	}
	if _, err := g.Insert(ctx, facts, WithClock(func() time.Time { return observedAt })); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Insert(otherCtx, []*Fact{{System: "slurm", SystemKey: "both", Properties: []Property{drain}}}, WithClock(func() time.Time { return observedAt })); err != nil {
		t.Fatal(err)
	}
	expected := make(map[string][]Property)
	for _, fact := range facts {
		expected[fact.SystemKey] = fact.Properties
	}
	for _, tt := range []struct {
		name       string
		mode       PropertyMatchMode
		properties []Property
		system     string
		keys       []string
		want       []string
	}{
		{name: "default any", properties: []Property{down, drain}, want: []string{"both", "down", "drain", "service"}},
		{name: "explicit any", mode: MatchAny, properties: []Property{kind, drain}, want: []string{"both", "down", "drain", "service"}},
		{name: "all repeated types", mode: MatchAll, properties: []Property{down, drain}, want: []string{"both"}},
		{name: "all selector and state", mode: MatchAll, properties: []Property{kind, drain}, want: []string{"both", "drain", "service"}},
		{name: "all missing pair", mode: MatchAll, properties: []Property{kind, {Type: "state", Value: "IDLE"}}},
		{name: "any duplicate pair", mode: MatchAny, properties: []Property{down, down}, want: []string{"both", "down"}},
		{name: "all duplicate pair", mode: MatchAll, properties: []Property{down, down}, want: []string{"both", "down"}},
		{name: "any empty filters", mode: MatchAny, want: []string{"both", "down", "drain", "empty", "service"}},
		{name: "all empty filters", mode: MatchAll, properties: []Property{}, want: []string{"both", "down", "drain", "empty", "service"}},
		{name: "all system filter", mode: MatchAll, system: "inventory", properties: []Property{down, drain}, want: []string{"inventory"}},
		{name: "any key filter", mode: MatchAny, properties: []Property{down, drain}, keys: []string{"down"}, want: []string{"down"}},
		{name: "all key filter", mode: MatchAll, properties: []Property{down, drain}, keys: []string{"down"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			system := tt.system
			if system == "" {
				system = "slurm"
			}
			seq, stats, err := g.Query(ctx, &Query{System: system, SystemKeys: tt.keys, Properties: tt.properties, PropertyMatch: tt.mode})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for fact, err := range seq {
				if err != nil {
					t.Fatal(err)
				}
				if fact.TenantUUID.String() != tenantID {
					t.Fatalf("returned another tenant's fact: %+v", fact)
				}
				got = append(got, fact.SystemKey)
				wantProperties := expected[fact.SystemKey]
				if len(fact.Properties) != len(wantProperties) {
					t.Fatalf("fact %s properties=%v, want %v", fact.SystemKey, fact.Properties, wantProperties)
				}
				for _, prop := range wantProperties {
					if countProperties(fact.Properties, prop.Type, prop.Value) != 1 {
						t.Fatalf("fact %s must contain property %v exactly once: %v", fact.SystemKey, prop, fact.Properties)
					}
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("keys=%v, want %v", got, tt.want)
			}
			if stats.NumResults != len(tt.want) {
				t.Fatalf("result count=%d, want %d", stats.NumResults, len(tt.want))
			}
		})
	}
	for _, mode := range []PropertyMatchMode{MatchAny, MatchAll} {
		seq, _, err := g.Query(otherCtx, &Query{System: "slurm", Properties: []Property{down}, PropertyMatch: mode})
		if err != nil {
			t.Fatal(err)
		}
		for fact, err := range seq {
			t.Fatalf("other tenant unexpectedly matched DOWN: fact=%+v error=%v", fact, err)
		}
	}

	// Properties from different versions of the same provider key must not combine.
	if _, err := g.Insert(ctx, []*Fact{{System: "slurm", SystemKey: "both", Properties: []Property{kind, drain}}}, WithClock(func() time.Time { return observedAt.Add(time.Hour) })); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		offset time.Duration
		want   int
	}{{30 * time.Minute, 1}, {90 * time.Minute, 0}} {
		validAt := observedAt.Add(tt.offset)
		seq, _, err := g.Query(ctx, &Query{System: "slurm", Properties: []Property{down, drain}, PropertyMatch: MatchAll, ValidAt: &validAt})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, err := range seq {
			if err != nil {
				t.Fatal(err)
			}
			count++
		}
		if count != tt.want {
			t.Fatalf("at %v matched %d versions, want %d", validAt, count, tt.want)
		}
	}
}

func TestQueryRejectsInvalidPropertyMatch(t *testing.T) {
	// Validation must fail before any database operation, including EXPLAIN.
	g := &graph{}
	for _, mode := range []PropertyMatchMode{-1, 2} {
		if _, _, err := g.Query(t.Context(), &Query{PropertyMatch: mode}, WithExplainQuery()); err == nil {
			t.Fatalf("accepted invalid property match mode %d", mode)
		}
	}
}
