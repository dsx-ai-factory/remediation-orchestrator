// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	nodehistory "github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

func TestAllHostsLeftTheCluster(t *testing.T) {
	tests := []struct {
		name         string
		facts        domainFacts
		wantComplete bool
		wantAt       time.Time
	}{
		{
			name: "every host gone completes when the last one leaves",
			facts: domainFacts{
				FirstSeen: map[string]time.Time{"h1": day(1), "h2": day(1)},
				Departed:  map[string]time.Time{"h1": day(5), "h2": day(7)},
			},
			wantComplete: true,
			wantAt:       day(7),
		},
		{
			// Either still present, or left and came back: both leave the host
			// out of Departed, and either way the domain is not done.
			name: "one host still in the cluster holds the domain back",
			facts: domainFacts{
				FirstSeen: map[string]time.Time{"h1": day(1), "h2": day(1)},
				Departed:  map[string]time.Time{"h1": day(5)},
			},
			wantComplete: false,
		},
		{
			name: "a domain with no hosts never completes",
			facts: domainFacts{
				FirstSeen: map[string]time.Time{},
				Departed:  map[string]time.Time{},
			},
			wantComplete: false,
		},
		{
			// Departure alone decides this rule; screen test results are not
			// consulted. Requiring test evidence was tried and dropped, because
			// the numbers that reproduced a hand-maintained burnup did not
			// apply that filter.
			name: "departure alone is enough",
			facts: domainFacts{
				FirstSeen: map[string]time.Time{"h1": day(1)},
				Departed:  map[string]time.Time{"h1": day(6)},
			},
			wantComplete: true,
			wantAt:       day(6),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotAt, gotComplete := allHostsLeftTheCluster(tt.facts)
			if gotComplete != tt.wantComplete {
				t.Fatalf("complete = %v, want %v", gotComplete, tt.wantComplete)
			}
			if tt.wantComplete && !gotAt.Equal(tt.wantAt) {
				t.Errorf("completed at = %v, want %v", gotAt, tt.wantAt)
			}
		})
	}
}

func TestBuildDomainMilestonesClampsCompletionBeforeArrival(t *testing.T) {
	// A host with a departure but no recorded arrival: the domain still has to
	// appear on the chart, and it cannot complete before it is available.
	factsByDomain := map[string]*domainFacts{
		"d1": {
			Domain:    "d1",
			FirstSeen: map[string]time.Time{},
			Departed:  map[string]time.Time{"h1": day(5)},
		},
	}

	milestones := buildDomainMilestones(factsByDomain, allHostsLeftTheCluster)
	if len(milestones) != 1 {
		t.Fatalf("milestones = %d, want 1", len(milestones))
	}
	if !milestones[0].AvailableAt.Equal(day(5)) {
		t.Errorf("available at = %v, want %v", milestones[0].AvailableAt, day(5))
	}
	if !milestones[0].CompletedAt.Equal(day(5)) {
		t.Errorf("completed at = %v, want %v", milestones[0].CompletedAt, day(5))
	}
}

func TestBuildDomainMilestonesDropsDomainsWithNoDates(t *testing.T) {
	factsByDomain := map[string]*domainFacts{
		"d1": {
			Domain:    "d1",
			FirstSeen: map[string]time.Time{},
			Departed:  map[string]time.Time{},
		},
	}

	if milestones := buildDomainMilestones(factsByDomain, allHostsLeftTheCluster); len(milestones) != 0 {
		t.Errorf("milestones = %d, want 0", len(milestones))
	}
}

func TestCollectDomainFactsSkipsNonNodes(t *testing.T) {
	// Both skips are guards a refactor could drop without any visible error:
	// Slurm's block padding would inflate a domain's host count, and hosts
	// outside the rack naming scheme would appear as junk domains.
	seen := day(1)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{"rack1-T01": "rack1"},
	}}

	facts, err := module.collectDomainFacts(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-T01", FirstSeen: &seen},
		{Hostname: "fake00007", FirstSeen: &seen},
		{Hostname: "login01", FirstSeen: &seen},
	})
	if err != nil {
		t.Fatalf("collectDomainFacts() error = %v", err)
	}

	if domains := slices.Sorted(maps.Keys(facts)); !slices.Equal(domains, []string{"rack1"}) {
		t.Fatalf("domains = %v, want [rack1]", domains)
	}
	if hosts := facts["rack1"].hosts(); !slices.Equal(hosts, []string{"rack1-T01"}) {
		t.Errorf("rack1 hosts = %v, want [rack1-T01]", hosts)
	}
}

func TestCollectDomainFactsFailsWhenRackNamingUnconfigured(t *testing.T) {
	// Without a rack naming pattern every host would silently resolve to no
	// domain, leaving an empty chart that looks like a fleet with no history.
	module := &Module{topologyProvider: &mockTopologyProvider{domainNameNotConfigured: true}}
	seen := day(1)

	_, err := module.collectDomainFacts(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-T01", FirstSeen: &seen},
	})
	if !errors.Is(err, topology.ErrRackNamingNotConfigured) {
		t.Fatalf("error = %v, want ErrRackNamingNotConfigured", err)
	}
}

func TestCollectDomainFactsFailsWhenProviderCannotAnswer(t *testing.T) {
	// A provider outage skipped like a miss would render an empty chart with
	// nothing failing anywhere.
	providerErr := errors.New("nautobot unreachable")
	module := &Module{topologyProvider: &mockTopologyProvider{domainNameErr: providerErr}}
	seen := day(1)

	_, err := module.collectDomainFacts(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-T01", FirstSeen: &seen},
	})
	if !errors.Is(err, providerErr) {
		t.Fatalf("error = %v, want the provider's own error propagated", err)
	}
}

func TestBuildDomainsBurnupSnapshotTableMatchesChart(t *testing.T) {
	// The whole point of the snapshot: whatever the table reports about the
	// fleet has to be what the chart above it plots.
	factsByDomain := map[string]*domainFacts{
		"d1": {Domain: "d1", FirstSeen: map[string]time.Time{"h1": day(1)}, Departed: map[string]time.Time{"h1": day(4)}},
		"d2": {Domain: "d2", FirstSeen: map[string]time.Time{"h1": day(2)}, Departed: map[string]time.Time{"h1": day(6)}},
		"d3": {Domain: "d3", FirstSeen: map[string]time.Time{"h1": day(3)}, Departed: map[string]time.Time{}},
		"d4": {Domain: "d4", FirstSeen: map[string]time.Time{"h1": day(5)}, Departed: map[string]time.Time{}},
	}

	snapshot := buildDomainsBurnupSnapshot(factsByDomain, day(20))
	data := burnupTableData(t, snapshot.Milestones, snapshot.Now, htmlutil.TableRequest{Page: 1, PageSize: 100}, burnupColDomain)

	if data.TotalItems != snapshot.Series.TotalKnown {
		t.Errorf("table rows = %d, chart total known = %d", data.TotalItems, snapshot.Series.TotalKnown)
	}

	unfinished := 0
	for _, row := range data.Rows {
		fields, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row is %T, want map[string]any", row)
		}
		if at, _ := fields[burnupColExited].(time.Time); at.IsZero() {
			unfinished++
		}
	}
	if unfinished != snapshot.Series.InProgress {
		t.Errorf("rows without an exit = %d, chart in progress = %d", unfinished, snapshot.Series.InProgress)
	}

	got := tableRowIDs(t, data, burnupColDomain)
	slices.Sort(got)
	want := make([]string, len(snapshot.Milestones))
	for i, milestone := range snapshot.Milestones {
		want[i] = milestone.ID
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("table domains = %v, chart domains = %v", got, want)
	}
}
