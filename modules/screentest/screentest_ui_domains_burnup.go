// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"time"

	nodehistory "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// domainFacts is everything the burnup knows about one domain, per host.
type domainFacts struct {
	Domain string
	// FirstSeen is the earliest census sighting of each host in the domain.
	FirstSeen map[string]time.Time
	// Departed is, per host, when it left the census for good. Hosts still
	// present, or that left and came back, are missing from this map.
	Departed map[string]time.Time
}

// hosts returns every hostname the domain is known by, from either record.
//
// A host can have a departure without an arrival when its earlier SEEN rows
// were deleted, so the two maps are unioned rather than keyed off FirstSeen
// alone: iterating arrivals only would make such a host invisible to the
// completion rule and silently drop its domain from the chart.
func (d domainFacts) hosts() []string {
	known := make(map[string]bool, len(d.FirstSeen)+len(d.Departed))
	for host := range d.FirstSeen {
		known[host] = true
	}
	for host := range d.Departed {
		known[host] = true
	}
	hosts := make([]string, 0, len(known))
	for host := range known {
		hosts = append(hosts, host)
	}
	slices.Sort(hosts)
	return hosts
}

// completionRule decides when a domain finished screen test, or reports false
// if it has not. Swapping the definition of "done" means swapping this
// function and nothing else.
type completionRule func(domainFacts) (time.Time, bool)

// allHostsLeftTheCluster treats a domain as finished when every one of its
// hosts has left the census for good, dated at the last one to leave.
//
// This is the handoff a burnup actually cares about: the rack is out of the
// screen test fleet and in production. It deliberately does not read phase
// results. Phase coverage is uneven in practice — a fleet can run SNST on
// every node while MRST and WLST reach an order of magnitude fewer — so a rule
// requiring a fixed phase set reports almost nothing complete.
//
// Whether this rule means anything is a property of the fleet, not of the code.
// It reproduces a hand-maintained bring-up burnup on a cluster where racks are
// removed after handoff, and reports almost nothing on a cluster where they
// stay and are moved between reservations instead. Check which shape a fleet
// has before trusting the line.
//
// A host counts as gone only when its latest census event is a departure, so a
// host that left and came back is not counted. The cost is that a recent point
// can revise downward if a host returns later; the alternative, holding
// departures back for a dwell period, understates the last days of the chart
// instead. Fleets whose nodes churn in and out frequently may want that trade
// the other way.
func allHostsLeftTheCluster(facts domainFacts) (time.Time, bool) {
	hosts := facts.hosts()
	if len(hosts) == 0 {
		return time.Time{}, false
	}
	var completed time.Time
	for _, host := range hosts {
		departedAt, ok := facts.Departed[host]
		if !ok {
			return time.Time{}, false
		}
		if departedAt.After(completed) {
			completed = departedAt
		}
	}
	return completed, true
}

// Column ID for the domain-identifying column of the per-domain table. The
// remaining columns (entered/exited/duration) are shared with Nodes Burnup;
// see burnupColEntered etc. in screentest_ui_burnup.go. The domain ID matches
// the key domainDetailHref reads, so the domain cell links through to its
// detail page.
const burnupColDomain = "domain"

// buildDomainMilestones reduces per-host facts to per-domain dates.
//
// A domain that completed without ever being seen would otherwise push the
// completion line above the availability line, which reads as impossible. That
// happens when census history predates a host or was pruned, so availability
// falls back to the completion instant rather than dropping the domain.
func buildDomainMilestones(factsByDomain map[string]*domainFacts, rule completionRule) []burnupMilestone {
	milestones := make([]burnupMilestone, 0, len(factsByDomain))
	for domainName, facts := range factsByDomain {
		milestone := burnupMilestone{ID: domainName}
		for _, seenAt := range facts.FirstSeen {
			if milestone.AvailableAt.IsZero() || seenAt.Before(milestone.AvailableAt) {
				milestone.AvailableAt = seenAt
			}
		}
		if completedAt, ok := rule(*facts); ok {
			milestone.CompletedAt = completedAt
			if milestone.AvailableAt.IsZero() || completedAt.Before(milestone.AvailableAt) {
				milestone.AvailableAt = completedAt
			}
		}
		if milestone.AvailableAt.IsZero() {
			continue
		}
		milestones = append(milestones, milestone)
	}
	slices.SortFunc(milestones, func(a, b burnupMilestone) int {
		return a.AvailableAt.Compare(b.AvailableAt)
	})
	return milestones
}

// collectDomainFacts groups per-host census records into per-domain facts.
// Hosts the provider cannot place (management, login) are skipped.
func (m *Module) collectDomainFacts(ctx context.Context, presence []nodehistory.NodePresence) (map[string]*domainFacts, error) {
	factsByDomain := make(map[string]*domainFacts)

	for _, host := range presence {
		if isSlurmTopologyPlaceholder(host.Hostname) {
			continue
		}
		domainName, err := m.topologyProvider.GetDomainName(ctx, host.Hostname)
		if err != nil {
			// skip only a miss; a provider failure must fail the page
			if errors.Is(err, topology.ErrNoDomainForHostname) {
				continue
			}
			return nil, err
		}

		facts := factsByDomain[domainName]
		if facts == nil {
			facts = &domainFacts{
				Domain:    domainName,
				FirstSeen: map[string]time.Time{},
				Departed:  map[string]time.Time{},
			}
			factsByDomain[domainName] = facts
		}
		if host.FirstSeen != nil {
			facts.FirstSeen[host.Hostname] = *host.FirstSeen
		}
		if departedAt, departed := host.Departed(); departed {
			facts.Departed[host.Hostname] = departedAt
		}
	}

	return factsByDomain, nil
}

func (m *Module) getDomainsBurnupSnapshot(ctx context.Context) (burnupSnapshot, error) {
	presence, err := m.nodePresenceProvider.NodePresences(ctx)
	if err != nil {
		return burnupSnapshot{}, fmt.Errorf("failed to get node presence: %w", err)
	}

	factsByDomain, err := m.collectDomainFacts(ctx, presence)
	if err != nil {
		return burnupSnapshot{}, fmt.Errorf("failed to group hosts into domains: %w", err)
	}

	return buildDomainsBurnupSnapshot(factsByDomain, time.Now()), nil
}

// buildDomainsBurnupSnapshot reduces facts to milestones once; the series is a
// view of that same slice rather than a second pass over the census.
func buildDomainsBurnupSnapshot(factsByDomain map[string]*domainFacts, now time.Time) burnupSnapshot {
	milestones := buildDomainMilestones(factsByDomain, allHostsLeftTheCluster)
	return burnupSnapshot{
		Milestones: milestones,
		Series:     buildBurnupSeries(milestones, now),
		Now:        now,
	}
}

func (m *Module) handleDomainsBurnup(w http.ResponseWriter, r *http.Request) {
	tenantCtx := tenant.FromContext(r.Context())
	if tenantCtx != nil && !tenantCtx.TopologyAvailable {
		// Domains come from the rack-naming configuration, so the chart cannot
		// exist without it; mirror the domains summary page's 404.
		htmlutil.WriteNotFound(w, r, "Topology not available")
		return
	}
	if m.nodePresenceProvider == nil {
		// Both burnup pages need the presence census to establish fleet arrival
		// and departure times. Builds without a database have no presence store.
		htmlutil.WriteNotFound(w, r, "Node history not available")
		return
	}

	// The chart and the table below it are both views of this one snapshot.
	// Reading the census here rather than inside the data provider is what
	// makes that hold whatever order the table machinery calls its callbacks
	// in, and whether or not it reaches the provider at all.
	snapshot, err := m.getDomainsBurnupSnapshot(r.Context())
	if err != nil {
		m.logger.Error("failed to build domains burnup snapshot", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to build burnup series")
		return
	}

	table, tblErr := htmlutil.NewTable(htmlutil.TableOptions{
		ID:    "screentest-domains-burnup-table",
		Title: "Time in screen test",
		// The two dates are milestones in the fleet's life, not in a test run,
		// so say which milestone each one is.
		Subtitle: "Entered is when a domain became able to screen test. Exited is when it completed screen test.",
		BasePath: "/screen-test/domains-burnup",
		// Four columns of milestone data do not fill a page on their own, so
		// each one takes a share of the slack instead of a fixed width. The
		// floors are what the cell needs to read whole.
		Columns: []htmlutil.Column{
			{
				ID:                burnupColDomain,
				Header:            "Domain",
				Sortable:          true,
				Filterable:        true,
				FilterDescription: "Supports SLURM syntax, e.g. domain[001-003]",
				Width:             flexColumnWidth("200px"),
				Href:              domainDetailHref(tenant.IdentifierFromContext(r.Context())),
			},
			{ID: burnupColEntered, Header: "Entered", Sortable: true, Width: flexColumnWidth(htmlutil.TimestampColumnWidth)},
			{ID: burnupColExited, Header: "Exited", Sortable: true, Width: flexColumnWidth(htmlutil.TimestampColumnWidth)},
			{ID: burnupColDuration, Header: "Duration", Sortable: true, Width: flexColumnWidth(htmlutil.DurationColumnWidth)},
		},
		// The first size is the default, and a whole fleet fits on one page at
		// today's scale. Pagination stays wired for one that outgrows it.
		PageSizes:   []int{100, 250, 500},
		DefaultSort: &htmlutil.SortOption{Column: burnupColEntered, Direction: htmlutil.SortDesc},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			// A domain still in screen test has a zero exit, which
			// formatTimeCell renders as the in-progress dash.
			burnupColEntered: formatTimeCell,
			burnupColExited:  formatTimeCell,
		},
	}, burnupTableDataProvider(snapshot.Milestones, snapshot.Now, burnupColDomain))
	if tblErr != nil {
		m.logger.Error("failed to create domains burnup table", "error", tblErr)
		htmlutil.WriteInternalServerError(w, r, "Failed to create table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		data := burnupPage("domains", "Domains Burnup", "Domains entering the fleet and finishing screen test", "Domains Known", snapshot.Series, tableHTML)
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_burnup.html", data)
	}
	table.CreateHandler(pageRenderer)(w, r)
}
