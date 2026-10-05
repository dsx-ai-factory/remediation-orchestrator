// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package knowledge

import (
	"context"
	"iter"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestTopologyFactsFromRecordsUsesHostnameSystemKeyAndAcceptsDynamicProperties(t *testing.T) {
	facts := TopologyFactsFromRecords([]*TopologyRecord{
		{
			Hostname: " nvl72d007-T14 ",
			Properties: []Property{
				{Type: "csp", Value: "aws"},
				{Type: "region", Value: "us-east-1"},
				{Type: "capacity_block_id", Value: "cbr-001"},
				{Type: "gpu_serial", Value: "1655224094441"},
				{Type: "provider_specific_identity", Value: "keep-me"},
			},
		},
	})

	if len(facts) != 1 {
		t.Fatalf("expected 1 fact, got %d", len(facts))
	}
	f := facts[0]
	if f.System != TopologySystemName {
		t.Fatalf("expected system %q, got %q", TopologySystemName, f.System)
	}
	if f.SystemKey != "nvl72d007-T14" {
		t.Fatalf("expected hostname system key, got %q", f.SystemKey)
	}

	assertHasTopologyProperty(t, f.Properties, "hostname", "nvl72d007-T14")
	assertHasTopologyProperty(t, f.Properties, "csp", "aws")
	assertHasTopologyProperty(t, f.Properties, "region", "us-east-1")
	assertHasTopologyProperty(t, f.Properties, "capacity_block_id", "cbr-001")
	assertHasTopologyProperty(t, f.Properties, "gpu_serial", "1655224094441")
	assertHasTopologyProperty(t, f.Properties, "provider_specific_identity", "keep-me")
}

func TestTopologyFactsFromRecordsMergesDuplicateHostnames(t *testing.T) {
	facts := TopologyFactsFromRecords([]*TopologyRecord{
		{
			Hostname:   "dgx-001",
			Properties: []Property{{Type: "csp", Value: "oci"}, {Type: "fabric_id", Value: "fabric-001"}},
		},
		{
			Hostname:   "dgx-001",
			Properties: []Property{{Type: "fabric_id", Value: "fabric-001"}, {Type: "host_id", Value: "host-001"}},
		},
	})

	if len(facts) != 1 {
		t.Fatalf("expected 1 merged fact, got %d", len(facts))
	}
	assertHasTopologyProperty(t, facts[0].Properties, "hostname", "dgx-001")
	assertHasTopologyProperty(t, facts[0].Properties, "csp", "oci")
	assertHasTopologyProperty(t, facts[0].Properties, "fabric_id", "fabric-001")
	assertHasTopologyProperty(t, facts[0].Properties, "host_id", "host-001")
}

func TestInsertTopologyRecordsInsertsFacts(t *testing.T) {
	kg := &fakeTopologyGraph{}

	stats, err := InsertTopologyRecords(context.Background(), kg, []*TopologyRecord{
		{
			Hostname: "dgx-001",
			Properties: []Property{
				{Type: "csp", Value: "aws"},
				{Type: "region", Value: "us-east-1"},
			},
		},
	})
	if err != nil {
		t.Fatalf("insert failed: %v", err)
	}
	if len(kg.inserted) != 1 {
		t.Fatalf("expected 1 inserted fact, got %d", len(kg.inserted))
	}
	if stats.NumFacts != 1 {
		t.Fatalf("expected stats for 1 fact, got %d", stats.NumFacts)
	}

	if kg.inserted[0].System != TopologySystemName || kg.inserted[0].SystemKey != "dgx-001" {
		t.Fatalf("unexpected inserted fact: %#v", kg.inserted[0])
	}
	assertHasTopologyProperty(t, kg.inserted[0].Properties, "hostname", "dgx-001")
	assertHasTopologyProperty(t, kg.inserted[0].Properties, "csp", "aws")
	assertHasTopologyProperty(t, kg.inserted[0].Properties, "region", "us-east-1")
}

func TestInsertTopologyRecordsClosesDisappearedHosts(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := New(pool)
	ctx := t.Context()

	if _, err := InsertTopologyRecords(ctx, kg, []*TopologyRecord{
		{
			Hostname:   "dgx-001",
			Properties: []Property{{Type: "csp", Value: "aws"}},
		},
		{
			Hostname:   "dgx-002",
			Properties: []Property{{Type: "csp", Value: "aws"}},
		},
	}); err != nil {
		t.Fatalf("initial topology insert failed: %v", err)
	}

	if _, err := InsertTopologyRecords(ctx, kg, []*TopologyRecord{
		{
			Hostname:   "dgx-001",
			Properties: []Property{{Type: "csp", Value: "aws"}},
		},
	}); err != nil {
		t.Fatalf("second topology insert failed: %v", err)
	}

	current := queryTopologyFacts(t, kg, &Query{System: TopologySystemName})
	if len(current) != 1 {
		t.Fatalf("expected 1 current topology fact after host disappeared, got %d: %#v", len(current), current)
	}
	if current[0].SystemKey != "dgx-001" {
		t.Fatalf("expected only dgx-001 to remain current, got %q", current[0].SystemKey)
	}

	var closedCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*)
		FROM knowledgegraph_facts
		WHERE system = $1
		  AND system_key = $2
		  AND upper(valid_at) IS NOT NULL
	`, TopologySystemName, "dgx-002").Scan(&closedCount); err != nil {
		t.Fatalf("query closed topology fact count: %v", err)
	}
	if closedCount != 1 {
		t.Fatalf("expected dgx-002 to be closed, got %d closed facts", closedCount)
	}
}

func TestInsertTopologyRecordsEmptyScanClosesOnlyTenantTopology(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := New(pool)
	firstTenant := tenantcontext.WithTenantUUIDInContext(t.Context(), "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	secondTenant := tenantcontext.WithTenantUUIDInContext(t.Context(), "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	for _, tenantCtx := range []context.Context{firstTenant, secondTenant} {
		if _, err := InsertTopologyRecords(tenantCtx, kg, []*TopologyRecord{{Hostname: "host"}}); err != nil {
			t.Fatalf("insert topology: %v", err)
		}
	}
	if _, err := kg.Insert(firstTenant, []*Fact{{System: "other", SystemKey: "host"}}); err != nil {
		t.Fatalf("insert other system: %v", err)
	}
	if _, err := InsertTopologyRecords(firstTenant, kg, nil); err != nil {
		t.Fatalf("empty topology scan: %v", err)
	}

	if facts := queryTopologyFacts(t, kg, &Query{System: TopologySystemName}, firstTenant); len(facts) != 0 {
		t.Fatalf("first tenant has %d current topology facts after empty scan", len(facts))
	}
	if facts := queryTopologyFacts(t, kg, &Query{System: TopologySystemName}, secondTenant); len(facts) != 1 {
		t.Fatalf("second tenant has %d current topology facts, want 1", len(facts))
	}
	if facts := queryTopologyFacts(t, kg, &Query{System: "other"}, firstTenant); len(facts) != 1 {
		t.Fatalf("other system has %d current facts, want 1", len(facts))
	}
}

func TestInsertTopologyRecordsSnapshotsAreTenantScoped(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	kg := New(pool)
	ctx := t.Context()
	ociCtx := tenantcontext.WithTenantUUIDInContext(ctx, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	gcpCtx := tenantcontext.WithTenantUUIDInContext(ctx, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb")

	if _, err := InsertTopologyRecords(ociCtx, kg, []*TopologyRecord{
		{
			Hostname:   "oci-host",
			Properties: []Property{{Type: "csp", Value: "oci"}},
		},
	}); err != nil {
		t.Fatalf("insert OCI topology: %v", err)
	}

	if _, err := InsertTopologyRecords(gcpCtx, kg, []*TopologyRecord{
		{
			Hostname:   "gcp-host",
			Properties: []Property{{Type: "csp", Value: "gcp"}},
		},
	}); err != nil {
		t.Fatalf("insert GCP topology: %v", err)
	}

	ociFacts := queryTopologyFacts(t, kg, &Query{System: TopologySystemName}, ociCtx)
	if len(ociFacts) != 1 || ociFacts[0].SystemKey != "oci-host" {
		t.Fatalf("expected OCI tenant topology to remain current, got %#v", ociFacts)
	}
	assertHasTopologyProperty(t, ociFacts[0].Properties, "csp", "oci")

	gcpFacts := queryTopologyFacts(t, kg, &Query{System: TopologySystemName}, gcpCtx)
	if len(gcpFacts) != 1 || gcpFacts[0].SystemKey != "gcp-host" {
		t.Fatalf("expected GCP tenant topology to remain current, got %#v", gcpFacts)
	}
	assertHasTopologyProperty(t, gcpFacts[0].Properties, "csp", "gcp")
}

type fakeTopologyGraph struct {
	inserted []*Fact
}

func (g *fakeTopologyGraph) Insert(_ context.Context, facts []*Fact, _ ...InsertOption) (*InsertStats, error) {
	g.inserted = facts
	return &InsertStats{NumFacts: len(facts)}, nil
}

func (g *fakeTopologyGraph) Query(context.Context, *Query, ...QueryOption) (iter.Seq2[*Fact, error], *QueryStats, error) {
	return func(yield func(*Fact, error) bool) {
	}, &QueryStats{}, nil
}

func (g *fakeTopologyGraph) QueryLinkedHistory(context.Context, string, string, []string, ...QueryLinkedHistoryOption) ([]*LinkedPeriod, *QueryStats, error) {
	return nil, &QueryStats{}, nil
}

func assertHasTopologyProperty(t *testing.T, props []Property, propType, value string) {
	t.Helper()
	for _, prop := range props {
		if prop.Type == propType && prop.Value == value {
			return
		}
	}
	t.Fatalf("expected property %s=%q in %#v", propType, value, props)
}

func queryTopologyFacts(t *testing.T, kg Graph, q *Query, ctxs ...context.Context) []*Fact {
	t.Helper()

	ctx := context.Background()
	if len(ctxs) > 0 {
		ctx = ctxs[0]
	}
	seq, _, err := kg.Query(ctx, q)
	if err != nil {
		t.Fatalf("query failed: %v", err)
	}
	var facts []*Fact
	for fact, err := range seq {
		if err != nil {
			t.Fatalf("query iteration failed: %v", err)
		}
		facts = append(facts, fact)
	}
	return facts
}
