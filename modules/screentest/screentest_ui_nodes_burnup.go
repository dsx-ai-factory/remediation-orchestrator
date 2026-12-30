// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"time"

	nodehistory "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
)

// Column ID for the node-identifying column of the per-node table. The
// remaining columns (entered/exited/duration) are shared with Domains Burnup;
// see burnupColEntered etc. in screentest_ui_burnup.go. The node ID matches
// the key nodeDetailHref reads, so the node cell links through to its detail
// page.
const burnupColNode = "node"

// buildNodeMilestones reduces each host's presence record straight to its
// milestones. Unlike buildDomainMilestones (screentest_ui_domains_burnup.go),
// a node has no sub-parts to roll up: its own census arrival and departure
// are the two dates directly.
//
// A host is run through the same domain-name filter collectDomainFacts uses
// so hosts topology cannot place — management, login — are excluded here too.
// Left unfiltered, those hosts never depart the census and become permanent
// rows: a floor "In Progress" can never clear, and (since the earliest one is
// usually the oldest host Remediation Orchestrator has ever recorded) a start date that drags
// the chart's x-axis back to first deployment. A deployment with no rack
// naming configured skips the filter rather than losing every host:
// ErrRackNamingNotConfigured means the provider cannot answer for anyone, not
// that no host belongs anywhere, and this page has no other topology
// dependency to fall back on.
//
// A host with a departure but no arrival keeps its departure, dated as though
// it arrived and left the same instant. That record shape comes from census
// history being pruned behind a host that really did finish screen test, so
// dropping it would understate both the fleet and the completed count, and
// would disagree with Domains Burnup, where domainFacts.hosts unions arrivals
// with departures for the same reason. Backfilling availability from the
// completion, rather than leaving it zero, is what keeps the completed line
// from rising above the available line — the same fallback
// buildDomainMilestones applies to a domain that completed without ever being
// seen.
func (m *Module) buildNodeMilestones(ctx context.Context, presence []nodehistory.NodePresence) ([]burnupMilestone, error) {
	milestones := make([]burnupMilestone, 0, len(presence))
	for _, host := range presence {
		if isSlurmTopologyPlaceholder(host.Hostname) {
			continue
		}
		departedAt, departed := host.Departed()
		if host.FirstSeen == nil && !departed {
			// Neither date: nothing to plot and nothing to count.
			continue
		}
		if _, err := m.topologyProvider.GetDomainName(ctx, host.Hostname); err != nil {
			switch {
			case errors.Is(err, topology.ErrNoDomainForHostname):
				continue
			case errors.Is(err, topology.ErrRackNamingNotConfigured):
				// No topology to filter by; keep every host.
			default:
				return nil, err
			}
		}
		milestone := burnupMilestone{ID: host.Hostname}
		if host.FirstSeen != nil {
			milestone.AvailableAt = *host.FirstSeen
		}
		if departed {
			milestone.CompletedAt = departedAt
			if milestone.AvailableAt.IsZero() || departedAt.Before(milestone.AvailableAt) {
				milestone.AvailableAt = departedAt
			}
		}
		milestones = append(milestones, milestone)
	}
	slices.SortFunc(milestones, func(a, b burnupMilestone) int {
		return a.AvailableAt.Compare(b.AvailableAt)
	})
	return milestones, nil
}

func (m *Module) getNodesBurnupSnapshot(ctx context.Context) (burnupSnapshot, error) {
	presence, err := m.nodePresenceProvider.NodePresences(ctx)
	if err != nil {
		return burnupSnapshot{}, fmt.Errorf("failed to get node presence: %w", err)
	}

	milestones, err := m.buildNodeMilestones(ctx, presence)
	if err != nil {
		return burnupSnapshot{}, fmt.Errorf("failed to filter node presence by domain: %w", err)
	}
	now := time.Now()
	return burnupSnapshot{
		Milestones: milestones,
		Series:     buildBurnupSeries(milestones, now),
		Now:        now,
	}, nil
}

// nodeDetailHref links a table row's node cell through to the node's detail
// page. Mirrors the Href used for the Node column elsewhere (e.g.
// screentest_ui_domain_nodes.go), which takes the short hostname.
func nodeDetailHref(row any) string {
	fields, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	hostname, _ := fields[burnupColNode].(string)
	if hostname == "" {
		return ""
	}
	return "/screen-test/node/" + url.PathEscape(shortHostname(hostname))
}

// handleNodesBurnup serves /screen-test/nodes-burnup: the node-level
// counterpart to Domains Burnup (screentest_ui_domains_burnup.go) — same
// available/completed chart and milestone table, one row per node's own
// census arrival and departure instead of a domain's roll-up of every node
// inside it.
func (m *Module) handleNodesBurnup(w http.ResponseWriter, r *http.Request) {
	// Unlike Domains Burnup, a missing topology configuration does not 404
	// this page: buildNodeMilestones treats ErrRackNamingNotConfigured as "no
	// filter available" rather than a failure, so the page still renders with
	// every host included.
	if m.nodePresenceProvider == nil {
		// Both burnup pages need the presence census to establish fleet arrival
		// and departure times. Builds without a database have no presence store.
		htmlutil.WriteNotFound(w, r, "Node history not available")
		return
	}

	snapshot, err := m.getNodesBurnupSnapshot(r.Context())
	if err != nil {
		m.logger.Error("failed to build nodes burnup snapshot", "error", err)
		htmlutil.WriteInternalServerError(w, r, "Failed to build burnup series")
		return
	}

	table, tblErr := htmlutil.NewTable(htmlutil.TableOptions{
		ID:    "screentest-nodes-burnup-table",
		Title: "Time in screen test",
		// The two dates are milestones in the node's life, not in a test run,
		// so say which milestone each one is.
		Subtitle: "Entered is when a node became able to screen test. Exited is when it completed screen test.",
		BasePath: "/screen-test/nodes-burnup",
		// Four columns of milestone data do not fill a page on their own, so
		// each one takes a share of the slack instead of a fixed width. The
		// floors are what the cell needs to read whole.
		Columns: []htmlutil.Column{
			{
				ID:                burnupColNode,
				Header:            "Node",
				Sortable:          true,
				Filterable:        true,
				FilterDescription: "Supports SLURM syntax, e.g. node[001-003]",
				Width:             flexColumnWidth("200px"),
				Href:              nodeDetailHref,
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
			// A node still in screen test has a zero exit, which
			// formatTimeCell renders as the in-progress dash.
			burnupColEntered: formatTimeCell,
			burnupColExited:  formatTimeCell,
		},
	}, burnupTableDataProvider(snapshot.Milestones, snapshot.Now, burnupColNode))
	if tblErr != nil {
		m.logger.Error("failed to create nodes burnup table", "error", tblErr)
		htmlutil.WriteInternalServerError(w, r, "Failed to create table")
		return
	}

	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		data := burnupPage("nodes", "Nodes Burnup", "Nodes entering the fleet and finishing screen test", "Nodes Known", snapshot.Series, tableHTML)
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_burnup.html", data)
	}
	table.CreateHandler(pageRenderer)(w, r)
}
