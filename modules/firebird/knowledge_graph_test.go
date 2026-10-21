// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
)

func TestBMsToFactsUsesConfiguredHostnameTagAndAllowlistedTags(t *testing.T) {
	t.Parallel()
	facts := bmsToFacts([]*BM{{
		ID:             "bm.1",
		ProjectID:      "project.default",
		Name:           "node-1",
		LifecycleState: "RUNNING",
		PowerState:     "ON",
		MachineTypeID:  "machine.1",
		IPAddress:      "192.0.2.10",
		Tags: map[string]string{
			"canonical-hostname": "host-1",
			"role":               "compute",
			"secret":             "must-not-sync",
		},
	}}, []string{"role"}, "canonical-hostname")
	if len(facts) != 1 || facts[0].SystemKey != "bm.1" {
		t.Fatalf("facts = %+v", facts)
	}
	properties := map[string]string{}
	for _, property := range facts[0].Properties {
		properties[property.Type] = property.Value
	}
	if properties["hostname"] != "host-1" || properties["tag.role"] != "compute" {
		t.Fatalf("properties = %+v", properties)
	}
	if _, exists := properties["tag.secret"]; exists {
		t.Fatalf("non-allowlisted tag was synchronized: %+v", properties)
	}
}

func TestBMsToFactsOmitsHostnameWithoutConfiguredTagValue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		hostnameTag string
	}{
		{name: "tag not configured"},
		{name: "tag missing from BM", hostnameTag: "canonical-hostname"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			facts := bmsToFacts([]*BM{{
				ID:   "bm.1",
				Name: "display-name-is-not-a-hostname",
			}}, nil, test.hostnameTag)
			if len(facts) != 1 {
				t.Fatalf("facts = %+v", facts)
			}
			for _, property := range facts[0].Properties {
				if property.Type == "hostname" {
					t.Fatalf("unexpected hostname property = %+v", property)
				}
			}
		})
	}
}

func TestBMsToFactsSkipsNilBMs(t *testing.T) {
	t.Parallel()
	if facts := bmsToFacts([]*BM{nil}, nil, "hostname"); len(facts) != 0 {
		t.Fatalf("facts = %+v, want empty", facts)
	}
}

type recordingFactInserter struct {
	facts        []*knowledge.Fact
	fullSnapshot bool
}

func (r *recordingFactInserter) Insert(
	_ context.Context,
	facts []*knowledge.Fact,
	options ...knowledge.InsertOption,
) (*knowledge.InsertStats, error) {
	r.facts = facts
	config := knowledge.InsertConfig{}
	for _, option := range options {
		option(&config)
	}
	r.fullSnapshot = config.FullSnapshot
	return &knowledge.InsertStats{}, nil
}

func TestSyncKnowledgeGraphFactsKeepsBMsOutOfActivityResult(t *testing.T) {
	t.Parallel()
	graph := &recordingFactInserter{}
	bms := &fakeBMService{tenantListResponses: []*v1.ListBMsResponse{{
		Items: []*v1.BM{{Id: "bm.1", Name: "node-1"}},
	}}}
	activities := newActivities(&staticClientAcquirer{client: &client{
		bms:            bms,
		requestTimeout: time.Second,
	}})
	result, err := syncKnowledgeGraphFacts(
		context.Background(),
		activities,
		ModuleConfig{},
		graph,
		syncKnowledgeGraphFactsArgs{Config: workflowKnowledgeGraphConfig{}},
	)
	if err != nil {
		t.Fatalf("syncKnowledgeGraphFacts() error = %v", err)
	}
	if result.BMsProcessed != 1 {
		t.Fatalf("BMsProcessed = %d, want 1", result.BMsProcessed)
	}
	if !graph.fullSnapshot {
		t.Fatal("knowledge graph insert did not use full-snapshot semantics")
	}
	if len(graph.facts) != 1 || graph.facts[0].SystemKey != "bm.1" {
		t.Fatalf("inserted facts = %+v", graph.facts)
	}
}
