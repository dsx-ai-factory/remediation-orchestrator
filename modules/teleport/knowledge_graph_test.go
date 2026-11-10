// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package teleport

import (
	"context"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// makeNode builds a Node for use in tests.
func makeNode(name, hostname, friendlyName string, labels map[string]string) *Node {
	return &Node{
		Name:         name,
		Hostname:     hostname,
		FriendlyName: friendlyName,
		Labels:       labels,
	}
}

// findProp returns the value of the first property matching propType on fact, and
// whether it was found.
func findProp(fact *knowledge.Fact, propType string) (string, bool) {
	for _, p := range fact.Properties {
		if p.Type == propType {
			return p.Value, true
		}
	}
	return "", false
}

// hasProp returns true if fact has a property with the given type and value.
func hasProp(fact *knowledge.Fact, propType, propValue string) bool {
	v, ok := findProp(fact, propType)
	return ok && v == propValue
}

func TestNodesToFacts_BasicProperties(t *testing.T) {
	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "DGX Node 1", nil),
	}

	facts := nodesToFacts(nodes, nil)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}

	f := facts[0]

	if f.System != "teleport" {
		t.Errorf("expected system 'teleport', got %q", f.System)
	}
	if f.SystemKey != "uuid-001" {
		t.Errorf("expected system_key 'uuid-001', got %q", f.SystemKey)
	}
	if !hasProp(f, "hostname", "dgx-001") {
		t.Errorf("expected hostname property 'dgx-001'")
	}
	if !hasProp(f, "teleport_node_id", "uuid-001") {
		t.Errorf("expected teleport_node_id property 'uuid-001'")
	}
	if !hasProp(f, "friendly_name", "DGX Node 1") {
		t.Errorf("expected friendly_name property 'DGX Node 1'")
	}
}

func TestNodesToFacts_FriendlyNameOmittedWhenEmpty(t *testing.T) {
	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", nil),
	}

	facts := nodesToFacts(nodes, nil)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if _, ok := findProp(facts[0], "friendly_name"); ok {
		t.Errorf("expected no friendly_name property when FriendlyName is empty")
	}
}

func TestNodesToFacts_AllowedLabelsEmitted(t *testing.T) {
	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", map[string]string{
			"cluster":  "cluster01",
			"env":      "production",
			"internal": "ignored",
		}),
	}

	facts := nodesToFacts(nodes, []string{"cluster", "env"})

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	f := facts[0]

	if !hasProp(f, "cluster", "cluster01") {
		t.Errorf("expected cluster property 'cluster01'")
	}
	if !hasProp(f, "env", "production") {
		t.Errorf("expected env property 'production'")
	}
	if _, ok := findProp(f, "internal"); ok {
		t.Errorf("expected 'internal' label to be filtered out")
	}
}

func TestNodesToFacts_LabelNotInAllowSetDropped(t *testing.T) {
	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", map[string]string{
			"cluster": "cluster01",
			"env":     "production",
		}),
	}

	facts := nodesToFacts(nodes, []string{"cluster"})

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if !hasProp(facts[0], "cluster", "cluster01") {
		t.Errorf("expected cluster property")
	}
	if _, ok := findProp(facts[0], "env"); ok {
		t.Errorf("expected env to be dropped when not in allow-set")
	}
}

func TestNodesToFacts_EmptyLabelValueSkipped(t *testing.T) {
	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", map[string]string{
			"cluster": "cluster01",
			"env":     "", // empty — should not be emitted
		}),
	}

	facts := nodesToFacts(nodes, []string{"cluster", "env"})

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if _, ok := findProp(facts[0], "env"); ok {
		t.Errorf("expected env property to be absent when value is empty")
	}
	if !hasProp(facts[0], "cluster", "cluster01") {
		t.Errorf("expected cluster property to be present")
	}
}

func TestNodesToFacts_EmptyInput(t *testing.T) {
	facts := nodesToFacts(nil, nil)
	if len(facts) != 0 {
		t.Errorf("expected 0 facts for nil input, got %d", len(facts))
	}
}

func TestSyncKnowledgeGraph_FactsPersistedToDB(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)

	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", map[string]string{"cluster": "cluster01"}),
		makeNode("uuid-002", "dgx-002", "DGX Node 2", map[string]string{"cluster": "cluster01"}),
	}

	facts := nodesToFacts(nodes, []string{"cluster"})

	if _, err := kg.Insert(ctx, facts, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "teleport"})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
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

	f1 := found["uuid-001"]
	if f1 == nil {
		t.Fatal("missing fact for uuid-001")
	}
	if !hasProp(f1, "hostname", "dgx-001") {
		t.Errorf("expected hostname property on uuid-001")
	}
	if !hasProp(f1, "cluster", "cluster01") {
		t.Errorf("expected cluster property on uuid-001")
	}

	f2 := found["uuid-002"]
	if f2 == nil {
		t.Fatal("missing fact for uuid-002")
	}
	if !hasProp(f2, "friendly_name", "DGX Node 2") {
		t.Errorf("expected friendly_name property on uuid-002")
	}
}

// TestSyncKnowledgeGraph_FullSnapshotClosesFacts verifies that a second sync with
// fewer nodes closes facts for nodes no longer in the response.
func TestSyncKnowledgeGraph_FullSnapshotClosesFacts(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)

	sync1 := []*Node{
		makeNode("uuid-001", "dgx-001", "", nil),
		makeNode("uuid-002", "dgx-002", "", nil),
	}

	if _, err := kg.Insert(ctx, nodesToFacts(sync1, nil), knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}

	// Second sync: uuid-002 is gone.
	sync2 := []*Node{
		makeNode("uuid-001", "dgx-001", "", nil),
	}

	if _, err := kg.Insert(ctx, nodesToFacts(sync2, nil), knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "teleport"})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}

	var active []string
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		active = append(active, fact.SystemKey)
	}

	if len(active) != 1 {
		t.Errorf("expected 1 active fact after full snapshot, got %d: %v", len(active), active)
	}
	if len(active) == 1 && active[0] != "uuid-001" {
		t.Errorf("expected active fact to be uuid-001, got %q", active[0])
	}
}

func TestInsertKnowledgeGraphFacts_NodePath(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	a := &activities{}

	nodes := []*Node{
		makeNode("uuid-001", "dgx-001", "", map[string]string{"cluster": "cluster01"}),
	}

	_, err := a.insertKnowledgeGraphFacts(ctx, kg, insertKnowledgeGraphFactsArgs{Nodes: nodes})
	if err != nil {
		t.Fatalf("insertKnowledgeGraphFacts failed: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "teleport"})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}

	var facts []*knowledge.Fact
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("iteration error: %v", err)
		}
		facts = append(facts, fact)
	}

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if !hasProp(facts[0], "hostname", "dgx-001") {
		t.Errorf("expected hostname property 'dgx-001'")
	}
}

// TestSyncKnowledgeGraph_EmptySnapshotClosesTeleportFacts verifies that an
// empty discovery result passed through the activity closes the tenant's
// current Teleport facts while leaving other systems, other tenants, and
// history untouched.
func TestSyncKnowledgeGraph_EmptySnapshotClosesTeleportFacts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)
	a := &activities{}
	tenantA := tenantcontext.WithTenantUUIDInContext(t.Context(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tenantB := tenantcontext.WithTenantUUIDInContext(t.Context(), "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	query := func(ctx context.Context, q *knowledge.Query) []*knowledge.Fact {
		t.Helper()
		seq, _, err := kg.Query(ctx, q)
		if err != nil {
			t.Fatalf("Query failed: %v", err)
		}
		var facts []*knowledge.Fact
		for fact, err := range seq {
			if err != nil {
				t.Fatalf("query iteration failed: %v", err)
			}
			facts = append(facts, fact)
		}
		return facts
	}
	one := func(ctx context.Context, system string) *knowledge.Fact {
		t.Helper()
		facts := query(ctx, &knowledge.Query{System: system})
		if len(facts) != 1 || facts[0].SystemKey != "uuid-001" || facts[0].ValidTo != nil {
			t.Fatalf("expected one current %s fact for uuid-001, got %d facts", system, len(facts))
		}
		return facts[0]
	}

	for _, ctx := range []context.Context{tenantA, tenantB} {
		_, err := a.insertKnowledgeGraphFacts(ctx, kg, insertKnowledgeGraphFactsArgs{
			Nodes: []*Node{makeNode("uuid-001", "dgx-001", "", nil)},
		})
		if err != nil {
			t.Fatalf("nonempty activity failed: %v", err)
		}
	}
	if _, err := kg.Insert(tenantA, []*knowledge.Fact{{System: "other", SystemKey: "uuid-001"}}); err != nil {
		t.Fatalf("insert other system failed: %v", err)
	}
	initial := one(tenantA, "teleport")
	other := one(tenantA, "other")
	secondTenant := one(tenantB, "teleport")
	historicalQuery := &knowledge.Query{
		System: "teleport", SystemKeys: []string{"uuid-001"}, ValidAt: &initial.ValidFrom,
	}

	var closedAt *time.Time
	for round := range 2 {
		if _, err := a.insertKnowledgeGraphFacts(tenantA, kg, insertKnowledgeGraphFactsArgs{Nodes: []*Node{}}); err != nil {
			t.Fatalf("empty activity round %d failed: %v", round, err)
		}
		if facts := query(tenantA, &knowledge.Query{System: "teleport"}); len(facts) != 0 {
			t.Fatalf("round %d: expected no current tenant A teleport facts, got %d", round, len(facts))
		}
		if got := one(tenantA, "other"); got.ID != other.ID || !got.ValidFrom.Equal(other.ValidFrom) {
			t.Fatalf("round %d: other-system fact changed", round)
		}
		if got := one(tenantB, "teleport"); got.ID != secondTenant.ID || !got.ValidFrom.Equal(secondTenant.ValidFrom) {
			t.Fatalf("round %d: other-tenant fact changed", round)
		}
		history := query(tenantA, historicalQuery)
		if len(history) != 1 || history[0].ID != initial.ID || history[0].ValidTo == nil {
			t.Fatalf("round %d: expected original fact to be retained as closed history, got %d facts", round, len(history))
		}
		if !history[0].ValidFrom.Equal(initial.ValidFrom) {
			t.Fatalf("round %d: historical start changed", round)
		}
		if closedAt != nil && !history[0].ValidTo.Equal(*closedAt) {
			t.Fatalf("round %d: repeated empty snapshot changed closure time from %v to %v", round, *closedAt, *history[0].ValidTo)
		}
		closedAt = history[0].ValidTo
	}
}
