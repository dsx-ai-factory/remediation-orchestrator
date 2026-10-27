// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"slices"
	"testing"
	"time"

	nodehistory "github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func day(n int) time.Time {
	return time.Date(2026, 6, n, 12, 0, 0, 0, time.UTC)
}

// TestBurnupPageDerivesExpectedIDs checks burnupPage's ID format strings and
// the sibling link each page offers to the other. It does not verify the TSX
// side agrees with the IDs; the burnup e2e specs cover that.
func TestBurnupPageDerivesExpectedIDs(t *testing.T) {
	tests := []struct {
		idPrefix         string
		wantMountID      string
		wantDataID       string
		wantBundleName   string
		wantSiblingHref  string
		wantSiblingLabel string
	}{
		{
			idPrefix:         "domains",
			wantMountID:      "domains-burnup-chart-root",
			wantDataID:       "domains-burnup-chart-data",
			wantBundleName:   "screen_test_domains_burnup.tsx",
			wantSiblingHref:  "/screen-test/nodes-burnup",
			wantSiblingLabel: "View Nodes Burnup",
		},
		{
			idPrefix:         "nodes",
			wantMountID:      "nodes-burnup-chart-root",
			wantDataID:       "nodes-burnup-chart-data",
			wantBundleName:   "screen_test_nodes_burnup.tsx",
			wantSiblingHref:  "/screen-test/domains-burnup",
			wantSiblingLabel: "View Domains Burnup",
		},
	}

	for _, tt := range tests {
		t.Run(tt.idPrefix, func(t *testing.T) {
			data := burnupPage(tt.idPrefix, "Title", "Subtitle", "Known", burnupSeries{}, "")
			if got := data["PageDescription"]; got != "Subtitle" {
				t.Errorf("PageDescription = %q, want %q", got, "Subtitle")
			}
			if got := data["MountID"]; got != tt.wantMountID {
				t.Errorf("MountID = %q, want %q", got, tt.wantMountID)
			}
			if got := data["DataID"]; got != tt.wantDataID {
				t.Errorf("DataID = %q, want %q", got, tt.wantDataID)
			}
			if got := data["BundleName"]; got != tt.wantBundleName {
				t.Errorf("BundleName = %q, want %q", got, tt.wantBundleName)
			}
			// Each page links to the other one, so neither is a dead end.
			if got := data["SiblingHref"]; got != tt.wantSiblingHref {
				t.Errorf("SiblingHref = %q, want %q", got, tt.wantSiblingHref)
			}
			if got := data["SiblingLabel"]; got != tt.wantSiblingLabel {
				t.Errorf("SiblingLabel = %q, want %q", got, tt.wantSiblingLabel)
			}
		})
	}
}

func TestNodePresenceDeparted(t *testing.T) {
	seen, unseen := day(1), day(4)

	tests := []struct {
		name         string
		presence     nodehistory.NodePresence
		wantDeparted bool
		wantAt       time.Time
	}{
		{
			name:         "last event is a departure",
			presence:     nodehistory.NodePresence{LastSeen: &seen, LastUnseen: &unseen},
			wantDeparted: true,
			wantAt:       unseen,
		},
		{
			name:     "came back after leaving",
			presence: nodehistory.NodePresence{LastSeen: &unseen, LastUnseen: &seen},
		},
		{
			name:     "never left",
			presence: nodehistory.NodePresence{LastSeen: &seen},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotAt, gotDeparted := tt.presence.Departed()
			if gotDeparted != tt.wantDeparted {
				t.Fatalf("departed = %v, want %v", gotDeparted, tt.wantDeparted)
			}
			if tt.wantDeparted && !gotAt.Equal(tt.wantAt) {
				t.Errorf("departed at = %v, want %v", gotAt, tt.wantAt)
			}
		})
	}
}

func TestBuildBurnupSeriesIsMonotone(t *testing.T) {
	milestones := []burnupMilestone{
		{ID: "d1", AvailableAt: day(1), CompletedAt: day(3)},
		{ID: "d2", AvailableAt: day(2)},
		{ID: "d3", AvailableAt: day(2), CompletedAt: day(4)},
	}

	series := buildBurnupSeries(milestones, day(5))

	if len(series.Points) != 5 {
		t.Fatalf("points = %d, want 5 (day 1 through day 5)", len(series.Points))
	}
	wantAvailable := []int{1, 3, 3, 3, 3}
	wantCompleted := []int{0, 0, 1, 2, 2}
	for i, point := range series.Points {
		if point.Available != wantAvailable[i] {
			t.Errorf("point %d (%s) available = %d, want %d", i, point.Date, point.Available, wantAvailable[i])
		}
		if point.Completed != wantCompleted[i] {
			t.Errorf("point %d (%s) completed = %d, want %d", i, point.Date, point.Completed, wantCompleted[i])
		}
	}
	if series.TotalKnown != 3 {
		t.Errorf("total known = %d, want 3", series.TotalKnown)
	}
	if series.InProgress != 1 {
		t.Errorf("in progress = %d, want 1", series.InProgress)
	}
}

func TestBuildBurnupSeriesNeverDecreases(t *testing.T) {
	milestones := []burnupMilestone{
		{ID: "d1", AvailableAt: day(1), CompletedAt: day(2)},
		{ID: "d2", AvailableAt: day(3), CompletedAt: day(4)},
		{ID: "d3", AvailableAt: day(5)},
	}

	series := buildBurnupSeries(milestones, day(8))

	prev := burnupPoint{}
	for i, point := range series.Points {
		if point.Available < prev.Available {
			t.Errorf("point %d: available fell from %d to %d", i, prev.Available, point.Available)
		}
		if point.Completed < prev.Completed {
			t.Errorf("point %d: completed fell from %d to %d", i, prev.Completed, point.Completed)
		}
		if point.Completed > point.Available {
			t.Errorf("point %d: completed %d exceeds available %d", i, point.Completed, point.Available)
		}
		prev = point
	}
}

func TestBuildBurnupSeriesEmpty(t *testing.T) {
	series := buildBurnupSeries(nil, day(3))
	if len(series.Points) != 0 {
		t.Errorf("points = %d, want 0", len(series.Points))
	}
	if series.TotalKnown != 0 || series.InProgress != 0 {
		t.Errorf("totals = (%d, %d), want (0, 0)", series.TotalKnown, series.InProgress)
	}
}

// tableMilestones covers the cases the table has to order: three finished
// rows and one still running, on dates distinct enough that every column
// sorts into one order. IDs are named like domains ("d-alpha") since these
// helpers back both TestBuildBurnupTableData* (generic) and the
// domains-specific TestBuildDomainsBurnupSnapshotTableMatchesChart.
// tableNow is the instant the unfinished row in tableMilestones is measured
// against, well after every date in the fixture.
var tableNow = day(20)

func tableMilestones() []burnupMilestone {
	return []burnupMilestone{
		{ID: "d-alpha", AvailableAt: day(1), CompletedAt: day(5)},
		{ID: "d-beta", AvailableAt: day(3), CompletedAt: day(9)},
		{ID: "d-gamma", AvailableAt: day(4), CompletedAt: day(6)},
		{ID: "d-delta", AvailableAt: day(7)},
	}
}

func tableRowIDs(t *testing.T, data htmlutil.TableData, idColumn string) []string {
	t.Helper()
	ids := make([]string, len(data.Rows))
	for i, row := range data.Rows {
		fields, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row %d is %T, want map[string]any", i, row)
		}
		id, ok := fields[idColumn].(string)
		if !ok {
			t.Fatalf("row %d id is %T, want string", i, fields[idColumn])
		}
		ids[i] = id
	}
	return ids
}

func burnupTableData(t *testing.T, milestones []burnupMilestone, now time.Time, req htmlutil.TableRequest, idColumn string) htmlutil.TableData {
	t.Helper()
	data, err := buildBurnupTableData(milestones, now, req, idColumn)
	if err != nil {
		t.Fatalf("buildBurnupTableData: %v", err)
	}
	return data
}

func TestBuildBurnupTableDataSorting(t *testing.T) {
	tests := []struct {
		name       string
		sortColumn string
		sortDir    htmlutil.SortDirection
		want       []string
	}{
		{
			// The page's default. Milestones arrive sorted oldest first, so
			// this is the reversal that default sort has to apply.
			name:       "default entered descending is newest first",
			sortColumn: burnupColEntered,
			sortDir:    htmlutil.SortDesc,
			want:       []string{"d-delta", "d-gamma", "d-beta", "d-alpha"},
		},
		{
			name:       "entered ascending matches the milestone order",
			sortColumn: burnupColEntered,
			sortDir:    htmlutil.SortAsc,
			want:       []string{"d-alpha", "d-beta", "d-gamma", "d-delta"},
		},
		{
			name:       "id ascending",
			sortColumn: burnupColDomain,
			sortDir:    htmlutil.SortAsc,
			want:       []string{"d-alpha", "d-beta", "d-delta", "d-gamma"},
		},
		{
			name:       "id descending",
			sortColumn: burnupColDomain,
			sortDir:    htmlutil.SortDesc,
			want:       []string{"d-gamma", "d-delta", "d-beta", "d-alpha"},
		},
		{
			name:       "exited ascending puts the unfinished row last",
			sortColumn: burnupColExited,
			sortDir:    htmlutil.SortAsc,
			want:       []string{"d-alpha", "d-gamma", "d-beta", "d-delta"},
		},
		{
			name:       "exited descending puts the unfinished row first",
			sortColumn: burnupColExited,
			sortDir:    htmlutil.SortDesc,
			want:       []string{"d-delta", "d-beta", "d-gamma", "d-alpha"},
		},
		{
			// Finished rows run 2d to 6d; the unfinished one is measured to
			// tableNow at 13d, which puts it above all of them.
			name:       "duration ascending is shortest first",
			sortColumn: burnupColDuration,
			sortDir:    htmlutil.SortAsc,
			want:       []string{"d-gamma", "d-alpha", "d-beta", "d-delta"},
		},
		{
			name:       "duration descending is longest first",
			sortColumn: burnupColDuration,
			sortDir:    htmlutil.SortDesc,
			want:       []string{"d-delta", "d-beta", "d-alpha", "d-gamma"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := burnupTableData(t, tableMilestones(), tableNow, htmlutil.TableRequest{
				Page:       1,
				PageSize:   100,
				SortColumn: tt.sortColumn,
				SortDir:    tt.sortDir,
			}, burnupColDomain)
			if got := tableRowIDs(t, data, burnupColDomain); !slices.Equal(got, tt.want) {
				t.Errorf("ids = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildBurnupTableDataFiltersByID(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		want   []string
	}{
		{
			name:   "no filter lists the fleet",
			filter: "",
			want:   []string{"d-alpha", "d-beta", "d-delta", "d-gamma"},
		},
		{
			name:   "one row",
			filter: "d-alpha",
			want:   []string{"d-alpha"},
		},
		{
			// Operators type names as they read them off a dashboard, which is
			// not always the case the fleet reports.
			name:   "case does not matter",
			filter: "D-GAMMA",
			want:   []string{"d-gamma"},
		},
		{
			name:   "a substring keeps every row sharing it",
			filter: "d-",
			want:   []string{"d-alpha", "d-beta", "d-delta", "d-gamma"},
		},
		{
			name:   "no match empties the table",
			filter: "d-omega",
			want:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := burnupTableData(t, tableMilestones(), tableNow, htmlutil.TableRequest{
				Page:       1,
				PageSize:   100,
				SortColumn: burnupColDomain,
				SortDir:    htmlutil.SortAsc,
				Filters:    map[string]string{burnupColDomain: tt.filter},
			}, burnupColDomain)

			if got := tableRowIDs(t, data, burnupColDomain); !slices.Equal(got, tt.want) {
				t.Errorf("ids = %v, want %v", got, tt.want)
			}
			// The footer counts what the filter left, not the fleet, or the
			// pager offers pages the filter has already emptied.
			if data.TotalItems != len(tt.want) {
				t.Errorf("total items = %d, want %d", data.TotalItems, len(tt.want))
			}
		})
	}
}

func TestBuildBurnupTableDataDoesNotReorderTheCallersSlice(t *testing.T) {
	// The same slice backs the chart, so sorting it in place would reorder the
	// milestones buildBurnupSeries walks.
	milestones := tableMilestones()
	burnupTableData(t, milestones, tableNow, htmlutil.TableRequest{Page: 1, PageSize: 100, SortColumn: burnupColDomain, SortDir: htmlutil.SortDesc}, burnupColDomain)

	if !slices.Equal(milestones, tableMilestones()) {
		t.Errorf("milestones were reordered: %v", milestones)
	}
}

func TestBuildBurnupTableDataPaginates(t *testing.T) {
	milestones := tableMilestones()
	req := htmlutil.TableRequest{PageSize: 2, SortColumn: burnupColDomain, SortDir: htmlutil.SortAsc}

	req.Page = 1
	first := burnupTableData(t, milestones, tableNow, req, burnupColDomain)
	req.Page = 2
	second := burnupTableData(t, milestones, tableNow, req, burnupColDomain)
	req.Page = 3
	third := burnupTableData(t, milestones, tableNow, req, burnupColDomain)

	if got := tableRowIDs(t, first, burnupColDomain); !slices.Equal(got, []string{"d-alpha", "d-beta"}) {
		t.Errorf("page 1 = %v", got)
	}
	if got := tableRowIDs(t, second, burnupColDomain); !slices.Equal(got, []string{"d-delta", "d-gamma"}) {
		t.Errorf("page 2 = %v", got)
	}
	if len(third.Rows) != 0 {
		t.Errorf("page 3 rows = %d, want 0", len(third.Rows))
	}
	// The footer reports the fleet, not the page, or a paged view reads as a
	// smaller fleet than the chart above it.
	for _, data := range []htmlutil.TableData{first, second, third} {
		if data.TotalItems != len(milestones) {
			t.Errorf("total items = %d, want %d", data.TotalItems, len(milestones))
		}
	}
}

func TestBuildBurnupTableDataRowShape(t *testing.T) {
	data := burnupTableData(t, tableMilestones(), tableNow, htmlutil.TableRequest{
		Page: 1, PageSize: 100, SortColumn: burnupColDomain, SortDir: htmlutil.SortAsc,
	}, burnupColDomain)

	alpha, ok := data.Rows[0].(map[string]any)
	if !ok {
		t.Fatalf("row is %T, want map[string]any", data.Rows[0])
	}
	if at, _ := alpha[burnupColEntered].(time.Time); !at.Equal(day(1)) {
		t.Errorf("entered = %v, want %v", alpha[burnupColEntered], day(1))
	}
	if at, _ := alpha[burnupColExited].(time.Time); !at.Equal(day(5)) {
		t.Errorf("exited = %v, want %v", alpha[burnupColExited], day(5))
	}

	// An unfinished row carries a zero exit rather than no key at all; the
	// cell is gated on the key being present, so dropping it would render a
	// blank where the in-progress dash belongs.
	delta, ok := data.Rows[2].(map[string]any)
	if !ok {
		t.Fatalf("row is %T, want map[string]any", data.Rows[2])
	}
	exited, present := delta[burnupColExited]
	if !present {
		t.Fatal("in-progress row has no exit key")
	}
	if at, _ := exited.(time.Time); !at.IsZero() {
		t.Errorf("exited = %v, want the zero instant", exited)
	}

	// Every row reports a duration, including the ones with no exit.
	for i, row := range data.Rows {
		fields, ok := row.(map[string]any)
		if !ok {
			t.Fatalf("row %d is %T, want map[string]any", i, row)
		}
		duration, _ := fields[burnupColDuration].(string)
		if duration == "" || duration == "-" {
			t.Errorf("row %d duration = %q, want a span", i, duration)
		}
	}
}

func TestBurnupMilestoneDuration(t *testing.T) {
	tests := []struct {
		name      string
		milestone burnupMilestone
		want      string
	}{
		{
			name:      "spans the days between the two milestones",
			milestone: burnupMilestone{AvailableAt: day(1), CompletedAt: day(5)},
			want:      "4d",
		},
		{
			// Still running, so the span is measured to now and keeps growing
			// rather than reading as empty.
			name:      "still in screen test is measured to now",
			milestone: burnupMilestone{AvailableAt: day(1)},
			want:      "2w 5d",
		},
		{
			// buildDomainMilestones clamps arrival to completion when the
			// census predates the host, which lands here as a zero span.
			name:      "a clamped milestone spans nothing",
			milestone: burnupMilestone{AvailableAt: day(5), CompletedAt: day(5)},
			want:      "0ms",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := burnupMilestoneDuration(tt.milestone, tableNow); got != tt.want {
				t.Errorf("duration = %q, want %q", got, tt.want)
			}
		})
	}
}
