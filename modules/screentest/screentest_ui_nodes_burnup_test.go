// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	nodehistory "github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

func TestBuildNodeMilestonesSkipsPlaceholdersAndDatelessHosts(t *testing.T) {
	// Neither guard has anything to do with topology: a placeholder is Slurm
	// block padding, not a host, and a host with neither date has nothing to
	// plot and nothing to count.
	seen := day(1)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{"rack1-t01": "rack1", "rack1-t02": "rack1"},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-t01", FirstSeen: &seen},
		{Hostname: "fake00007", FirstSeen: &seen},
		{Hostname: "rack1-t02", FirstSeen: nil},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	if len(milestones) != 1 || milestones[0].ID != "rack1-t01" {
		t.Fatalf("milestones = %v, want just rack1-t01", milestones)
	}
}

func TestBuildNodeMilestonesKeepsDepartureWithoutArrival(t *testing.T) {
	// Census history pruned behind a host that really did finish screen test
	// leaves a departure with no arrival. Dropping it would understate both
	// the fleet and the completed count, and would disagree with Domains
	// Burnup, which counts the same host through domainFacts.hosts. Its
	// availability is backfilled from the departure so the completed line
	// cannot rise above the available one.
	unseen := day(2)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{"rack1-t01": "rack1"},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-t01", FirstSeen: nil, LastUnseen: &unseen},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	if len(milestones) != 1 {
		t.Fatalf("milestones = %v, want one", milestones)
	}
	if got := milestones[0].CompletedAt; !got.Equal(unseen) {
		t.Errorf("CompletedAt = %v, want %v", got, unseen)
	}
	if got := milestones[0].AvailableAt; !got.Equal(unseen) {
		t.Errorf("AvailableAt = %v, want it backfilled to %v", got, unseen)
	}
}

func TestBuildNodeMilestonesClampsCompletionBeforeArrival(t *testing.T) {
	// Mirrors buildDomainMilestones: a departure predating the arrival would
	// otherwise plot a node as completing before it was available.
	seen, unseen := day(4), day(2)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{"rack1-t01": "rack1"},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-t01", FirstSeen: &seen, LastUnseen: &unseen},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	if len(milestones) != 1 {
		t.Fatalf("milestones = %v, want one", milestones)
	}
	if got := milestones[0].AvailableAt; !got.Equal(unseen) {
		t.Errorf("AvailableAt = %v, want clamped to %v", got, unseen)
	}
}

func TestBuildNodeMilestonesSkipsHostsTopologyCannotPlace(t *testing.T) {
	// A management or login host resolves to no domain; left in, it would
	// never depart the census and would permanently inflate "In Progress" and
	// "Nodes Known" (that's what this test guards against regressing).
	seen := day(1)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{"rack1-t01": "rack1"},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "rack1-t01", FirstSeen: &seen},
		{Hostname: "login01", FirstSeen: &seen},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	if len(milestones) != 1 || milestones[0].ID != "rack1-t01" {
		t.Fatalf("milestones = %v, want just rack1-t01", milestones)
	}
}

func TestBuildNodeMilestonesKeepsEveryHostWhenRackNamingUnconfigured(t *testing.T) {
	// A deployment with no rack naming pattern cannot place any host, but that
	// is not the same as every host being unplaceable: ErrRackNamingNotConfigured
	// means there is no filter to apply, not that the fleet is empty.
	seen := day(1)
	module := &Module{topologyProvider: &mockTopologyProvider{domainNameNotConfigured: true}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "node01", FirstSeen: &seen},
		{Hostname: "node02", FirstSeen: &seen},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	ids := make([]string, len(milestones))
	for i, m := range milestones {
		ids[i] = m.ID
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"node01", "node02"}) {
		t.Errorf("ids = %v, want [node01 node02]", ids)
	}
}

func TestBuildNodeMilestonesFailsWhenProviderCannotAnswer(t *testing.T) {
	// A provider outage skipped like a miss would render an empty chart with
	// nothing failing anywhere.
	providerErr := errors.New("nautobot unreachable")
	module := &Module{topologyProvider: &mockTopologyProvider{domainNameErr: providerErr}}
	seen := day(1)

	_, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "node01", FirstSeen: &seen},
	})
	if !errors.Is(err, providerErr) {
		t.Fatalf("error = %v, want the provider's own error propagated", err)
	}
}

func TestBuildNodeMilestonesSetsCompletedAtOnDeparture(t *testing.T) {
	seen, unseen := day(1), day(9)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{
			"node01": "rack1",
			"node02": "rack1",
		},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		// Departed for good.
		{Hostname: "node01", FirstSeen: &seen, LastSeen: &seen, LastUnseen: &unseen},
		// Still present.
		{Hostname: "node02", FirstSeen: &seen, LastSeen: &seen},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	byID := make(map[string]burnupMilestone, len(milestones))
	for _, m := range milestones {
		byID[m.ID] = m
	}

	if got := byID["node01"].CompletedAt; !got.Equal(unseen) {
		t.Errorf("node01 completed at = %v, want %v", got, unseen)
	}
	if got := byID["node02"].CompletedAt; !got.IsZero() {
		t.Errorf("node02 completed at = %v, want the zero instant (still present)", got)
	}
}

func TestBuildNodeMilestonesSortsByArrival(t *testing.T) {
	first, second := day(1), day(3)
	module := &Module{topologyProvider: &mockTopologyProvider{
		domainNameByHost: map[string]string{
			"node01": "rack1",
			"node02": "rack1",
		},
	}}

	milestones, err := module.buildNodeMilestones(t.Context(), []nodehistory.NodePresence{
		{Hostname: "node02", FirstSeen: &second},
		{Hostname: "node01", FirstSeen: &first},
	})
	if err != nil {
		t.Fatalf("buildNodeMilestones() error = %v", err)
	}

	if len(milestones) != 2 || milestones[0].ID != "node01" || milestones[1].ID != "node02" {
		t.Fatalf("milestones = %v, want [node01 node02]", milestones)
	}
}

func TestNodeDetailHref(t *testing.T) {
	tests := []struct {
		name string
		row  any
		want string
	}{
		{
			name: "short hostname",
			row:  map[string]any{burnupColNode: "rack1-t01"},
			want: "/screen-test/node/rack1-t01",
		},
		{
			name: "strips a domain suffix",
			row:  map[string]any{burnupColNode: "rack1-t01.cluster.example.com"},
			want: "/screen-test/node/rack1-t01",
		},
		{
			name: "missing field",
			row:  map[string]any{},
			want: "",
		},
		{
			name: "wrong row type",
			row:  "not a map",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := nodeDetailHref(tt.row); got != tt.want {
				t.Errorf("nodeDetailHref() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTopologyErrorSentinelsAreDistinguishable(t *testing.T) {
	// buildNodeMilestones's switch on errors.Is depends on providers never
	// wrapping the two sentinels around each other.
	if errors.Is(topology.ErrRackNamingNotConfigured, topology.ErrNoDomainForHostname) {
		t.Fatal("ErrRackNamingNotConfigured must not satisfy errors.Is(_, ErrNoDomainForHostname)")
	}
}

// mockNodePresenceProvider stands in for the history module, which
// handleNodesBurnup is the only page to depend on.
type mockNodePresenceProvider struct {
	presences []nodehistory.NodePresence
	err       error
}

func (m *mockNodePresenceProvider) NodePresences(context.Context) ([]nodehistory.NodePresence, error) {
	return m.presences, m.err
}

// nodesBurnupModule wires the two providers handleNodesBurnup reads plus a
// logger for its error paths. The template functions fall back to a no-op
// static URL provider when the context carries none, so the page renders
// without any further setup.
func nodesBurnupModule(presence NodePresenceProvider) *Module {
	return &Module{
		nodePresenceProvider: presence,
		topologyProvider: &mockTopologyProvider{
			domainNameByHost: map[string]string{"rack1-t01": "rack1", "rack1-t02": "rack1"},
		},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func TestHandleNodesBurnupRendersPage(t *testing.T) {
	seen, gone := day(1), day(3)
	module := nodesBurnupModule(&mockNodePresenceProvider{presences: []nodehistory.NodePresence{
		{Hostname: "rack1-t01", FirstSeen: &seen, LastSeen: &seen, LastUnseen: &gone},
		{Hostname: "rack1-t02", FirstSeen: &seen},
		// Topology cannot place this one, so it must not reach the page.
		{Hostname: "login01", FirstSeen: &seen},
	}})

	rec := httptest.NewRecorder()
	module.handleNodesBurnup(rec, httptest.NewRequest("GET", "/screen-test/nodes-burnup", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	body := rec.Body.String()

	// The chart's mount and data IDs are what the TSX entrypoint looks for; a
	// page missing either renders an empty box rather than failing outright.
	for _, want := range []string{"nodes-burnup-chart-root", "nodes-burnup-chart-data"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q", want)
		}
	}
	// Both placeable hosts appear, the unplaceable one does not.
	for _, want := range []string{"rack1-t01", "rack1-t02"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing host %q", want)
		}
	}
	if strings.Contains(body, "login01") {
		t.Error("body contains login01, which topology cannot place")
	}
	// The page is not in the nav, so its link back to Domains Burnup is the
	// only way out other than the back button.
	if !strings.Contains(body, "/screen-test/domains-burnup") || !strings.Contains(body, "View Domains Burnup") {
		t.Error("body missing the sibling link to Domains Burnup")
	}
}

func TestHandleNodesBurnupWithoutHistoryModule(t *testing.T) {
	// The census lives in the history module, which a deployment need not
	// configure; the page 404s rather than panicking on a nil provider.
	module := nodesBurnupModule(nil)
	module.nodePresenceProvider = nil

	rec := httptest.NewRecorder()
	module.handleNodesBurnup(rec, httptest.NewRequest("GET", "/screen-test/nodes-burnup", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestHandleNodesBurnupWhenPresenceLookupFails(t *testing.T) {
	module := nodesBurnupModule(&mockNodePresenceProvider{err: errors.New("census unavailable")})

	rec := httptest.NewRecorder()
	module.handleNodesBurnup(rec, httptest.NewRequest("GET", "/screen-test/nodes-burnup", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}
