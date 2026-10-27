// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"slices"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// burnupMilestone is one entity — a domain or a node — reduced to the two
// dates a burnup chart plots. Domains Burnup (screentest_ui_domains_burnup.go)
// and Nodes Burnup (screentest_ui_nodes_burnup.go) share this shape; only how
// ID and the two dates are derived differs between them, so everything from
// here down to the chart and table is one code path both pages call, and the
// two burnups cannot drift out of sync with each other.
type burnupMilestone struct {
	ID          string
	AvailableAt time.Time
	CompletedAt time.Time // zero when the entity has not completed
}

// burnupPoint is one day of the chart.
type burnupPoint struct {
	Date      string `json:"date"`
	Available int    `json:"available"`
	Completed int    `json:"completed"`
}

// burnupSeries is the payload a burnup page hands to the chart.
type burnupSeries struct {
	Points []burnupPoint `json:"points"`
	// Entities that have arrived but not finished, as of the last point.
	InProgress int `json:"in_progress"`
	TotalKnown int `json:"total_known"`
}

// burnupSnapshot is one request's view of a burnup page. The chart series and
// the per-row rows beneath it are both derived from Milestones, so the two
// cannot disagree about which entities exist or when they moved.
type burnupSnapshot struct {
	Milestones []burnupMilestone
	Series     burnupSeries
	// Now is the instant the series was cut at, kept so the duration of an
	// entity that has not exited is measured against the same clock the chart
	// stopped counting at.
	Now time.Time
}

// Column IDs shared by every burnup table. The entity-identifying column
// (domain vs. node) is declared by each page instead, since its ID and its
// Href differ between them.
const (
	burnupColEntered  = "entered_at"
	burnupColExited   = "exited_at"
	burnupColDuration = "duration"
)

// buildBurnupSeries walks every day from the first arrival to now, counting
// the entities that had reached each milestone by the end of that day.
//
// Both counts are cumulative over first-crossing dates, so neither can fall:
// an entity that is reset, pulled, or fails a later rerun keeps the day it
// first arrived and the day it first finished.
func buildBurnupSeries(milestones []burnupMilestone, now time.Time) burnupSeries {
	series := burnupSeries{Points: []burnupPoint{}, TotalKnown: len(milestones)}
	if len(milestones) == 0 {
		return series
	}

	// Milestones are sorted by arrival, so the first one bounds the axis.
	start := milestones[0].AvailableAt.UTC().Truncate(24 * time.Hour)
	end := now.UTC().Truncate(24 * time.Hour)

	for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
		// A milestone counts once the day it falls on has ended.
		cutoff := day.AddDate(0, 0, 1)
		point := burnupPoint{Date: day.Format(time.DateOnly)}
		for _, milestone := range milestones {
			if milestone.AvailableAt.Before(cutoff) {
				point.Available++
			}
			if !milestone.CompletedAt.IsZero() && milestone.CompletedAt.Before(cutoff) {
				point.Completed++
			}
		}
		series.Points = append(series.Points, point)
	}

	// The range is empty when every arrival is dated after now, which a
	// skewed clock or a bad occurred_at can produce. There is nothing to
	// plot, and no last point to read a progress count from.
	if len(series.Points) == 0 {
		return series
	}

	last := series.Points[len(series.Points)-1]
	series.InProgress = last.Available - last.Completed
	return series
}

// buildBurnupTableData turns the same milestones the chart was counted from
// into table rows, so the table restates the chart instead of re-deriving it
// from another source. idColumn is the entity-identifying column (burnupColDomain
// or burnupColNode); filtering narrows the rows only, since the chart above
// keeps plotting the whole fleet — a burnup of a hand-picked subset would read
// as a fleet that shrank.
func buildBurnupTableData(milestones []burnupMilestone, now time.Time, req htmlutil.TableRequest, idColumn string) (htmlutil.TableData, error) {
	idFilter, err := slurmutil.NewNodeListFilter(req.Filters[idColumn])
	if err != nil {
		return htmlutil.TableData{}, err
	}

	// Filtering copies, which is also what keeps the caller's slice, and so
	// the chart's own ordering, untouched by the sort below.
	sorted := make([]burnupMilestone, 0, len(milestones))
	for _, milestone := range milestones {
		if idFilter.Matches(milestone.ID) {
			sorted = append(sorted, milestone)
		}
	}
	dir := 1
	if req.SortDir == htmlutil.SortDesc {
		dir = -1
	}
	slices.SortFunc(sorted, func(a, b burnupMilestone) int {
		var c int
		switch req.SortColumn {
		case idColumn:
			c = cmp.Compare(a.ID, b.ID)
		case burnupColExited:
			c = compareExitTimes(a.CompletedAt, b.CompletedAt)
		case burnupColDuration:
			// Compare the spans, not the rendered strings, which would order
			// "9d" after "10w".
			c = cmp.Compare(burnupMilestoneElapsed(a, now), burnupMilestoneElapsed(b, now))
		default:
			c = a.AvailableAt.Compare(b.AvailableAt)
		}
		if c != 0 {
			return c * dir
		}
		// The tie-break is deliberately not reversed, so entities sharing an
		// instant keep one stable order whichever way the column is sorted.
		return cmp.Compare(a.ID, b.ID)
	})

	rows := make([]any, len(sorted))
	for i, milestone := range sorted {
		// The exit key is present even when zero: the formatter turns a zero
		// into the in-progress dash, where an absent key renders a blank cell.
		rows[i] = map[string]any{
			idColumn:          milestone.ID,
			burnupColEntered:  milestone.AvailableAt,
			burnupColExited:   milestone.CompletedAt,
			burnupColDuration: burnupMilestoneDuration(milestone, now),
		}
	}

	paged, total := paginateRows(rows, req.Page, req.PageSize)
	return htmlutil.TableData{Rows: paged, TotalItems: total}, nil
}

// burnupMilestoneElapsed is how long an entity has been in screen test: to
// its exit once it has one, and to now while it is still running, so every
// row reports a duration and a long-running one is visible as such.
func burnupMilestoneElapsed(milestone burnupMilestone, now time.Time) time.Duration {
	if milestone.CompletedAt.IsZero() {
		return now.Sub(milestone.AvailableAt)
	}
	return milestone.CompletedAt.Sub(milestone.AvailableAt)
}

// burnupMilestoneDuration renders that span. The row carries the rendered
// string rather than a time.Duration so the CSV export reads exactly what the
// cell shows; a bare duration would export Go's "96h0m0s".
func burnupMilestoneDuration(milestone burnupMilestone, now time.Time) string {
	return htmlutil.FormatDuration(burnupMilestoneElapsed(milestone, now))
}

// compareExitTimes orders an entity that has not exited after every entity
// that has. Comparing the zero instant directly would date them to year one,
// which puts the unfinished work at the top of an ascending sort.
func compareExitTimes(a, b time.Time) int {
	switch {
	case a.IsZero() && b.IsZero():
		return 0
	case a.IsZero():
		return 1
	case b.IsZero():
		return -1
	default:
		return a.Compare(b)
	}
}

// flexColumnWidth holds a column to a floor while letting it absorb a share of
// whatever width the page has left over, so the table spans the page rather
// than sitting in a narrow band on its left.
func flexColumnWidth(minWidth string) string {
	return fmt.Sprintf("minmax(%s, 1fr)", minWidth)
}

// burnupTableDataProvider adapts buildBurnupTableData to htmlutil's data
// provider signature, closing over the one snapshot both the chart and table
// on a burnup page read from.
func burnupTableDataProvider(milestones []burnupMilestone, now time.Time, idColumn string) htmlutil.DataProvider {
	return htmlutil.FuncDataProvider(func(_ context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return buildBurnupTableData(milestones, now, req, idColumn)
	})
}

// burnupSiblings pairs each burnup page with the other one. The two pages show
// the same milestones at different granularity, so a user reading one usually
// wants the other next: a domain that looks stalled is explained by the nodes
// inside it, and a slow node is only interesting against its domain's
// progress. Linking both ways saves a trip through the menu, which only lists
// Domains Burnup.
var burnupSiblings = map[string]struct {
	Href  string
	Label string
}{
	"domains": {Href: "/screen-test/nodes-burnup", Label: "View Nodes Burnup"},
	"nodes":   {Href: "/screen-test/domains-burnup", Label: "View Domains Burnup"},
}

// burnupPage builds the page data both burnup handlers hand to
// templates/screen_test_burnup.html. idPrefix is "domains" or "nodes"; every
// ID the page and its TSX entrypoint (screen_test_domains_burnup.tsx,
// screen_test_nodes_burnup.tsx, screen_test/burnup-chart.tsx) have to agree on
// — the chart mount ID, the JSON data script ID, and the Vite bundle name —
// derives from that one string instead of being hand-copied at each call
// site, where the three could drift from each other without anything
// catching it.
func burnupPage(idPrefix, title, subtitle, knownLabel string, series burnupSeries, table template.HTML) htmlutil.MapPage {
	page := htmlutil.MapPage{
		"Title":           title,
		"PageDescription": subtitle,
		"KnownLabel":      knownLabel,
		"MountID":         idPrefix + "-burnup-chart-root",
		"DataID":          idPrefix + "-burnup-chart-data",
		"BundleName":      "screen_test_" + idPrefix + "_burnup.tsx",
		"Series":          series,
		"Table":           table,
	}
	if sibling, ok := burnupSiblings[idPrefix]; ok {
		page["SiblingHref"] = sibling.Href
		page["SiblingLabel"] = sibling.Label
	}
	return page
}
