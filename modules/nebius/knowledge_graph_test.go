// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nebius

import (
	"context"
	"testing"

	commonv1 "github.com/nebius/gosdk/proto/nebius/common/v1"
	compute "github.com/nebius/gosdk/proto/nebius/compute/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

// makeInstance builds a compute.Instance for use in tests.
func makeInstance(id, name string, labels map[string]string, state compute.InstanceStatus_InstanceState, maintenanceEventID string) *compute.Instance {
	return &compute.Instance{
		Metadata: &commonv1.ResourceMetadata{
			Id:     id,
			Name:   name,
			Labels: labels,
		},
		Status: &compute.InstanceStatus{
			State:              state,
			MaintenanceEventId: maintenanceEventID,
		},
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

func TestInstancesToFacts_BasicProperties(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", nil, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, defaultKnowledgeGraphLabels, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}

	f := facts[0]

	if f.System != "nebius" {
		t.Errorf("expected system 'nebius', got %q", f.System)
	}
	if f.SystemKey != "inst-001" {
		t.Errorf("expected system_key 'inst-001', got %q", f.SystemKey)
	}
	if !hasProp(f, "name", "my-instance") {
		t.Errorf("expected name property 'my-instance'")
	}
	if !hasProp(f, "instance_id", "inst-001") {
		t.Errorf("expected instance_id property 'inst-001'")
	}
	if _, ok := findProp(f, "state"); !ok {
		t.Errorf("expected state property to be present")
	}
}

func TestInstancesToFacts_HostnameFromLabel(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", map[string]string{
			"bcm_hostname": "pool0-00001",
		}, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, nil, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if !hasProp(facts[0], "hostname", "pool0-00001") {
		t.Errorf("expected hostname property 'pool0-00001'")
	}
}

func TestInstancesToFacts_HostnameAbsentWhenLabelMissing(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", nil, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, nil, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if _, ok := findProp(facts[0], "hostname"); ok {
		t.Errorf("expected no hostname property when bcm_hostname label is absent")
	}
}

func TestInstancesToFacts_CustomHostnameLabel(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", map[string]string{
			"my_hostname":  "custom-host-001",
			"bcm_hostname": "should-not-be-used",
		}, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, nil, "my_hostname")

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if !hasProp(facts[0], "hostname", "custom-host-001") {
		t.Errorf("expected hostname from custom label 'my_hostname'")
	}
}

func TestInstancesToFacts_LabelProperties(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", map[string]string{
			"bcm_cluster":            "example-cluster",
			"bcm_cluster_generation": "2",
			"bcm_node_class":         "pool0",
			"bcm_node_index":         "3",
		}, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, defaultKnowledgeGraphLabels, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	f := facts[0]

	for propType, want := range map[string]string{
		"bcm_cluster":            "example-cluster",
		"bcm_cluster_generation": "2",
		"bcm_node_class":         "pool0",
		"bcm_node_index":         "3",
	} {
		if !hasProp(f, propType, want) {
			t.Errorf("expected property %q = %q", propType, want)
		}
	}
}

func TestInstancesToFacts_EmptyLabelValueSkipped(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", map[string]string{
			"bcm_cluster":            "example-cluster",
			"bcm_cluster_generation": "", // empty — should not be emitted
		}, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, defaultKnowledgeGraphLabels, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	if _, ok := findProp(facts[0], "bcm_cluster_generation"); ok {
		t.Errorf("expected bcm_cluster_generation to be absent when value is empty")
	}
	if !hasProp(facts[0], "bcm_cluster", "example-cluster") {
		t.Errorf("expected bcm_cluster property to be present")
	}
}

func TestInstancesToFacts_MaintenanceEventID(t *testing.T) {
	withEvent := makeInstance("inst-001", "with-event", nil, compute.InstanceStatus_RUNNING, "maint-abc123")
	withoutEvent := makeInstance("inst-002", "no-event", nil, compute.InstanceStatus_RUNNING, "")

	facts := instancesToFacts([]*compute.Instance{withEvent, withoutEvent}, nil, defaultHostnameLabel)

	if len(facts) != 2 {
		t.Fatalf("expected 2 facts, got %d", len(facts))
	}

	if !hasProp(facts[0], "maintenance_event_id", "maint-abc123") {
		t.Errorf("expected maintenance_event_id on instance with active event")
	}
	if _, ok := findProp(facts[1], "maintenance_event_id"); ok {
		t.Errorf("expected no maintenance_event_id on instance without active event")
	}
}

func TestInstancesToFacts_CustomLabelList(t *testing.T) {
	instances := []*compute.Instance{
		makeInstance("inst-001", "my-instance", map[string]string{
			"custom_label_a": "value-a",
			"custom_label_b": "value-b",
			"bcm_cluster":    "should-not-appear",
		}, compute.InstanceStatus_RUNNING, ""),
	}

	facts := instancesToFacts(instances, []string{"custom_label_a", "custom_label_b"}, defaultHostnameLabel)

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	f := facts[0]

	if !hasProp(f, "custom_label_a", "value-a") {
		t.Errorf("expected custom_label_a property")
	}
	if !hasProp(f, "custom_label_b", "value-b") {
		t.Errorf("expected custom_label_b property")
	}
	if _, ok := findProp(f, "bcm_cluster"); ok {
		t.Errorf("expected bcm_cluster to be absent when not in labels list")
	}
}

func TestInstancesToFacts_EmptyInput(t *testing.T) {
	facts := instancesToFacts(nil, defaultKnowledgeGraphLabels, defaultHostnameLabel)
	if len(facts) != 0 {
		t.Errorf("expected 0 facts for nil input, got %d", len(facts))
	}
}

// TestSyncKnowledgeGraph_FactsPersistedToDB verifies that instancesToFacts output
// is correctly persisted to and queryable from the knowledge graph.
func TestSyncKnowledgeGraph_FactsPersistedToDB(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)

	instances := []*compute.Instance{
		makeInstance("inst-001", "pool0-00001", map[string]string{
			"bcm_cluster":    "example-cluster",
			"bcm_hostname":   "pool0-00001",
			"bcm_node_class": "pool0",
		}, compute.InstanceStatus_RUNNING, ""),
		makeInstance("inst-002", "pool0-00002", map[string]string{
			"bcm_cluster":  "example-cluster",
			"bcm_hostname": "pool0-00002",
		}, compute.InstanceStatus_STOPPED, "maint-xyz"),
	}

	facts := instancesToFacts(instances, defaultKnowledgeGraphLabels, defaultHostnameLabel)

	if _, err := kg.Insert(ctx, facts, knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "nebius"})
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

	f1 := found["inst-001"]
	if f1 == nil {
		t.Fatal("missing fact for inst-001")
	}
	if !hasProp(f1, "hostname", "pool0-00001") {
		t.Errorf("expected hostname property on inst-001")
	}
	if !hasProp(f1, "bcm_cluster", "example-cluster") {
		t.Errorf("expected bcm_cluster property on inst-001")
	}

	f2 := found["inst-002"]
	if f2 == nil {
		t.Fatal("missing fact for inst-002")
	}
	if !hasProp(f2, "maintenance_event_id", "maint-xyz") {
		t.Errorf("expected maintenance_event_id property on inst-002")
	}
}

// TestSyncKnowledgeGraph_FullSnapshotClosesFacts verifies that a second sync with
// fewer instances closes facts for instances no longer in the response.
func TestSyncKnowledgeGraph_FullSnapshotClosesFacts(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.NewMaestroTestDB(t)
	kg := knowledge.New(pool)

	sync1 := []*compute.Instance{
		makeInstance("inst-001", "pool0-00001", nil, compute.InstanceStatus_RUNNING, ""),
		makeInstance("inst-002", "pool0-00002", nil, compute.InstanceStatus_RUNNING, ""),
	}

	if _, err := kg.Insert(ctx, instancesToFacts(sync1, nil, defaultHostnameLabel), knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("first Insert failed: %v", err)
	}

	// Second sync: inst-002 is gone.
	sync2 := []*compute.Instance{
		makeInstance("inst-001", "pool0-00001", nil, compute.InstanceStatus_RUNNING, ""),
	}

	if _, err := kg.Insert(ctx, instancesToFacts(sync2, nil, defaultHostnameLabel), knowledge.WithFullSnapshot()); err != nil {
		t.Fatalf("second Insert failed: %v", err)
	}

	seq, _, err := kg.Query(ctx, &knowledge.Query{System: "nebius"})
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
	if len(active) == 1 && active[0] != "inst-001" {
		t.Errorf("expected active fact to be inst-001, got %q", active[0])
	}
}
