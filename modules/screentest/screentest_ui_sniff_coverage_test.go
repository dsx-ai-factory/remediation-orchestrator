// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sniff"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const sniffCoverageTestTenantID = "tenant-a"

// sniffCoverageFixture is the seeded snapshot: one row per attention rank, so
// the default order is fully determined, plus a second test on one node.
func sniffCoverageFixture(now time.Time) []*sniff.NodeTestState {
	passed, failed := sniff.VerdictPassed, sniff.VerdictFailed
	at := func(ago time.Duration) *time.Time { t := now.Add(-ago); return &t }
	drainReason := "IDLE+DRAIN"
	return []*sniff.NodeTestState{
		{Hostname: "node-fail", TestName: "sniff_a", DatacenterNodeID: ptr("S-fail"), Disposition: sniff.DispositionEligible, Bucket: "fresh_fail", LatestVerdict: &failed, LatestVerdictAt: at(time.Hour)},
		{Hostname: "node-ghost", TestName: "sniff_a", Disposition: sniff.DispositionNotInRegistry, Bucket: "overdue"},
		{Hostname: "node-late", TestName: "sniff_a", DatacenterNodeID: ptr("S-late"), Disposition: sniff.DispositionEligible, Bucket: "overdue", LatestVerdict: &passed, LatestVerdictAt: at(5 * 24 * time.Hour)},
		{Hostname: "node-due", TestName: "sniff_a", DatacenterNodeID: ptr("S-due"), Disposition: sniff.DispositionEligible, Bucket: "due", LatestVerdict: &passed, LatestVerdictAt: at(3 * 24 * time.Hour)},
		{Hostname: "node-drain", TestName: "sniff_a", DatacenterNodeID: ptr("S-drain"), Disposition: sniff.DispositionDrained, EligibilityReason: &drainReason, Bucket: "due", LatestVerdict: &passed, LatestVerdictAt: at(30 * time.Hour)},
		{Hostname: "node-login", TestName: "sniff_a", Disposition: sniff.DispositionWrongPartition, Bucket: "not_applicable"},
		{Hostname: "node-ok", TestName: "sniff_a", DatacenterNodeID: ptr("S-ok"), Disposition: sniff.DispositionEligible, Bucket: "fresh_pass", LatestVerdict: &passed, LatestVerdictAt: at(10 * time.Minute)},
		{Hostname: "node-ok", TestName: "sniff_b", DatacenterNodeID: ptr("S-ok"), Disposition: sniff.DispositionEligible, Bucket: "queued", LatestVerdict: &passed, LatestVerdictAt: at(20 * time.Hour)},
	}
}

// sniffCoverageModule seeds a fresh database with the fixture under the
// default tenant, one stray row under another tenant, and, when tickAge is
// non-zero, a TICK_SUMMARY that old.
func sniffCoverageModule(t *testing.T, tickAge time.Duration) (*Module, context.Context) {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{
		TenantID:        sniffCoverageTestTenantID,
		SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID},
	})
	now := time.Now().UTC()
	if err := sniff.UpsertNodeTestStates(ctx, pool, sniffCoverageFixture(now)); err != nil {
		t.Fatalf("seed snapshot: %v", err)
	}
	otherCtx := tenantcontext.WithTenantUUIDInContext(context.Background(), "00000000-0000-0000-0000-000000000002")
	if err := sniff.UpsertNodeTestStates(otherCtx, pool, []*sniff.NodeTestState{
		{Hostname: "node-other", TestName: "sniff_a", Disposition: sniff.DispositionEligible, Bucket: "fresh_fail"},
	}); err != nil {
		t.Fatalf("seed other tenant: %v", err)
	}
	// The queued pair was launched four hours ago; the row's updated_at is
	// seconds old, so the page can only show 4h by reading the LAUNCHED event.
	if _, err := sniff.InsertDispatcherEvents(ctx, pool, []*sniff.DispatcherEvent{{
		OccurredAt: now.Add(-4 * time.Hour), WorkflowID: "sniff-dispatcher-wf", RunID: "run-1",
		Hostname: ptr("node-ok"), TestName: ptr("sniff_b"), EventType: sniff.EventTypeLaunched,
	}}); err != nil {
		t.Fatalf("seed launch: %v", err)
	}
	if tickAge != 0 {
		if _, err := sniff.InsertDispatcherEvents(ctx, pool, []*sniff.DispatcherEvent{{
			OccurredAt: now.Add(-tickAge), WorkflowID: "sniff-dispatcher-wf", RunID: "run-1",
			EventType: sniff.EventTypeTickSummary, Details: map[string]any{
				"exit": "complete",
				// Only sniff_a carries a cadence, so sniff_b exercises the
				// no-cadence rendering on the same page.
				"tests": map[string]any{"sniff_a": map[string]any{"min_run_lookback": "12h", "high_prio_lookback": "24h"}},
			},
		}}); err != nil {
			t.Fatalf("seed tick summary: %v", err)
		}
	}
	return &Module{logger: slogt.New(t), pool: pool}, ctx
}

func sniffCoveragePage(t *testing.T, module *Module, ctx context.Context, rawQuery string) string {
	t.Helper()
	target := sniffCoverageBasePath
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	module.handleSniffCoverage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sniff coverage %q status = %d, want 200: %s", rawQuery, rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

var sniffNodeLinkPattern = regexp.MustCompile(`href="/screen-test/node/([^"]+)"`)

// renderedSniffHosts returns the node column's link targets in row order.
func renderedSniffHosts(body string) []string {
	matches := sniffNodeLinkPattern.FindAllStringSubmatch(body, -1)
	hosts := make([]string, 0, len(matches))
	for _, m := range matches {
		hosts = append(hosts, m[1])
	}
	return hosts
}

func TestHandleSniffCoverageDefaultOrderAndCells(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)
	body := sniffCoveragePage(t, module, ctx, "")

	// Attention rank: the FAILED verdict, the registry gap, the eligible
	// overdue and due pairs, the queued pair, then the two ineligible nodes
	// by name, and the fresh pass last.
	wantOrder := []string{"node-fail", "node-ghost", "node-late", "node-due", "node-ok", "node-drain", "node-login", "node-ok"}
	if got := renderedSniffHosts(body); !slices.Equal(got, wantOrder) {
		t.Errorf("row order = %v, want %v", got, wantOrder)
	}
	for _, want := range []string{
		`<nve-badge status="danger">Not in registry</nve-badge>`,
		`<nve-badge status="unknown">Not applicable</nve-badge>`,
		`<nve-badge status="failed">Failed</nve-badge>`,
		`<nve-badge status="running">Queued</nve-badge>`,
		// Status column badges unique to that column (not duplicated by other columns).
		`<nve-badge status="danger">Missing</nve-badge>`,
		`<nve-badge status="unknown">Inactive</nve-badge>`,
		`<nve-badge status="success">OK</nve-badge>`,
		"IDLE+DRAIN",
		"Dispatcher last ran 5m ago",
		"Queued Since",
		// The queued pair's age comes from its LAUNCHED event, not from the
		// seconds-old updated_at of the seeded row.
		">4h 0m ago<",
		// The cadence from the tick summary reaches the legend and the test cell tooltip.
		`<strong>sniff_a</strong> due after 12h 0m, overdue after 1d 0h.`,
		`<span title="due after 12h 0m, overdue after 1d 0h">sniff_a</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(body, "node-other") {
		t.Error("page shows another tenant's row")
	}
}

func TestHandleSniffCoverageFilters(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)
	cases := map[string][]string{
		"filter_test=sniff_b":                            {"node-ok"},
		"filter_disposition=not-in-registry":             {"node-ghost"},
		"filter_bucket=not_applicable":                   {"node-login"},
		"filter_verdict=none":                            {"node-ghost", "node-login"},
		"filter_verdict=FAILED":                          {"node-fail"},
		"filter_node=OK":                                 {"node-ok", "node-ok"},
		"filter_test=sniff_a&filter_node=ok":             {"node-ok"},
		"filter_disposition=eligible&sort=node&dir=desc": {"node-ok", "node-ok", "node-late", "node-fail", "node-due"},
		// Bucket sorts by its own value; the attention order belongs to Status.
		"sort=bucket&dir=asc": {"node-drain", "node-due", "node-fail", "node-ok", "node-login", "node-ghost", "node-late", "node-ok"},
		// Only the queued pair has a queued-since time; every other row sorts after it by key.
		"sort=queued_since&dir=asc": {"node-ok", "node-drain", "node-due", "node-fail", "node-ghost", "node-late", "node-login", "node-ok"},
		// Every Status value selects exactly the rows at that attention rank.
		"filter_attn=failed":   {"node-fail"},
		"filter_attn=missing":  {"node-ghost"},
		"filter_attn=overdue":  {"node-late"},
		"filter_attn=due":      {"node-due"},
		"filter_attn=queued":   {"node-ok"},
		"filter_attn=inactive": {"node-drain", "node-login"},
		"filter_attn=ok":       {"node-ok"},
	}
	for query, want := range cases {
		t.Run(query, func(t *testing.T) {
			if got := renderedSniffHosts(sniffCoveragePage(t, module, ctx, query)); !slices.Equal(got, want) {
				t.Errorf("rows = %v, want %v", got, want)
			}
		})
	}
}

func TestHandleSniffCoverageSortsAgesWithMissingLast(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)

	// Ascending age: the newest verdict first, and the two pairs without a
	// verdict at the very end.
	asc := renderedSniffHosts(sniffCoveragePage(t, module, ctx, "sort=verdict_age&dir=asc"))
	if want := []string{"node-ok", "node-fail", "node-ok", "node-drain", "node-due", "node-late", "node-ghost", "node-login"}; !slices.Equal(asc, want) {
		t.Errorf("ascending = %v, want %v", asc, want)
	}
	desc := renderedSniffHosts(sniffCoveragePage(t, module, ctx, "sort=verdict_age&dir=desc"))
	if want := []string{"node-late", "node-due", "node-drain", "node-ok", "node-fail", "node-ok", "node-ghost", "node-login"}; !slices.Equal(desc, want) {
		t.Errorf("descending = %v, want %v", desc, want)
	}
}

func TestHandleSniffCoverageTableNavigationPreservesTenant(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)
	req := httptest.NewRequest(http.MethodGet, sniffCoverageBasePath+"?page=2&page_size=3&tenant="+sniffCoverageTestTenantID, nil).WithContext(ctx)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "table-content-"+sniffCoverageTableID)
	rec := httptest.NewRecorder()
	module.handleSniffCoverage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("table navigation status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := renderedSniffHosts(rec.Body.String()); !slices.Equal(got, []string{"node-due", "node-ok", "node-drain"}) {
		t.Errorf("page 2 rows = %v, want the fourth to sixth rows of the default order", got)
	}
	pushURL, err := url.Parse(rec.Header().Get("HX-Push-Url"))
	if err != nil {
		t.Fatalf("parse HX-Push-Url: %v", err)
	}
	if got := pushURL.Query().Get(tenant.QueryParam); got != sniffCoverageTestTenantID {
		t.Errorf("HX-Push-Url tenant = %q, want %q", got, sniffCoverageTestTenantID)
	}

	// A page past the end and a filter that matches nothing both render the
	// empty state rather than tripping over a slice bound.
	for _, query := range []string{"page=9&page_size=3", "filter_test=nope"} {
		if got := renderedSniffHosts(sniffCoveragePage(t, module, ctx, query)); len(got) != 0 {
			t.Errorf("%s rendered %v, want no rows", query, got)
		}
	}
}

func TestHandleSniffCoverageRendersUnknownBucket(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)
	// The dispatcher script owns the bucket vocabulary and can add to it
	// without a Remediation Orchestrator release, so a bucket this page has no label for must
	// still render and still be filterable.
	if err := sniff.UpsertNodeTestStates(ctx, module.pool, []*sniff.NodeTestState{
		{Hostname: "node-new", TestName: "sniff_a", Disposition: sniff.DispositionEligible, Bucket: "fresh_timeout"},
	}); err != nil {
		t.Fatalf("seed unknown bucket: %v", err)
	}
	body := sniffCoveragePage(t, module, ctx, "")
	if !strings.Contains(body, `<nve-badge status="unknown">fresh_timeout</nve-badge>`) {
		t.Error("an unknown bucket did not render its raw value")
	}
	if !strings.Contains(body, `value="fresh_timeout"`) {
		t.Error("an unknown bucket is missing from the bucket filter options")
	}
	if got := renderedSniffHosts(sniffCoveragePage(t, module, ctx, "filter_bucket=fresh_timeout")); !slices.Equal(got, []string{"node-new"}) {
		t.Errorf("filter on an unknown bucket = %v, want [node-new]", got)
	}
	// The Status column says Unknown rather than guessing, and the row is
	// findable by that status alone.
	if !strings.Contains(body, `<nve-badge status="unknown">Unknown</nve-badge>`) {
		t.Error("an unknown bucket did not read as Unknown in the Status column")
	}
	if got := renderedSniffHosts(sniffCoveragePage(t, module, ctx, "filter_attn=unknown")); !slices.Equal(got, []string{"node-new"}) {
		t.Errorf("filter_attn=unknown = %v, want [node-new]", got)
	}
	// It ranks right behind the attention group: after node-late (overdue), before node-due.
	if got := renderedSniffHosts(body); !slices.Equal(got[:5], []string{"node-fail", "node-ghost", "node-late", "node-new", "node-due"}) {
		t.Errorf("order with an unknown bucket = %v", got)
	}
}

func TestHandleSniffCoverageCSVExport(t *testing.T) {
	module, ctx := sniffCoverageModule(t, 5*time.Minute)
	req := httptest.NewRequest(http.MethodGet, sniffCoverageBasePath+"?format=csv&filter_node=node-fail", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	module.handleSniffCoverage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("csv export status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "0x") {
		t.Errorf("csv export leaks a pointer address:\n%s", body)
	}
	// The verdict and its time reach the file as text, not as the pointer
	// cells the page renders from, and the status as its label, not its key.
	for _, want := range []string{"node-fail", "FAILED", "Failed", time.Now().UTC().Format("2006-01-02T")} {
		if !strings.Contains(body, want) {
			t.Errorf("csv export is missing %q:\n%s", want, body)
		}
	}
}

func TestHandleSniffCoverageFreshness(t *testing.T) {
	t.Run("no tick recorded", func(t *testing.T) {
		module := &Module{logger: slogt.New(t), pool: dbtest.NewMaestroTestDB(t)}
		ctx := tenant.NewContext(t.Context(), &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID}})
		body := sniffCoveragePage(t, module, ctx, "")
		if !strings.Contains(body, "No dispatcher tick recorded") {
			t.Error("empty database did not warn that no tick was recorded")
		}
		if !strings.Contains(body, "No sniff coverage rows yet") {
			t.Error("empty database did not render the empty placeholder")
		}
	})
	t.Run("stale tick", func(t *testing.T) {
		module, ctx := sniffCoverageModule(t, 2*time.Hour)
		body := sniffCoveragePage(t, module, ctx, "")
		if !strings.Contains(body, "Dispatcher silent") || !strings.Contains(body, "2h 0m ago") || !strings.Contains(body, "more than 45m ago") {
			t.Errorf("stale tick not reported: %s", firstLineContaining(body, "Dispatcher"))
		}
	})
	t.Run("fresh tick", func(t *testing.T) {
		module, ctx := sniffCoverageModule(t, 5*time.Minute)
		body := sniffCoveragePage(t, module, ctx, "")
		if strings.Contains(body, "Dispatcher silent") || !strings.Contains(body, "Dispatcher last ran 5m ago") {
			t.Errorf("fresh tick misreported: %s", firstLineContaining(body, "Dispatcher"))
		}
	})
	t.Run("tick just inside the threshold is fresh", func(t *testing.T) {
		// The seed and the request are a few milliseconds apart, so the
		// closest testable point to the 45 minute edge is one minute inside it.
		module, ctx := sniffCoverageModule(t, sniffTickStaleAfter-time.Minute)
		body := sniffCoveragePage(t, module, ctx, "")
		if strings.Contains(body, "Dispatcher silent") || !strings.Contains(body, "Dispatcher last ran 44m ago") {
			t.Errorf("tick inside the threshold misreported: %s", firstLineContaining(body, "Dispatcher"))
		}
	})
}

func firstLineContaining(body, needle string) string {
	for _, line := range strings.Split(body, "\n") {
		if strings.Contains(line, needle) {
			return strings.TrimSpace(line)
		}
	}
	return "(no line mentions " + needle + ")"
}

func TestSniffStatusFor(t *testing.T) {
	t.Parallel()
	passed, failed := sniff.VerdictPassed, sniff.VerdictFailed
	// Most urgent first; every status must appear, in attention order.
	ladder := []struct {
		name        string
		disposition sniff.Disposition
		bucket      string
		verdict     *sniff.Verdict
		want        sniffStatus
	}{
		{"failed verdict outranks everything", sniff.DispositionEligible, "fresh_fail", &failed, sniffStatusFailed},
		{"registry gap", sniff.DispositionNotInRegistry, "overdue", nil, sniffStatusMissing},
		{"eligible overdue", sniff.DispositionEligible, "overdue", &passed, sniffStatusOverdue},
		{"bucket this page does not know", sniff.DispositionEligible, "some_future_bucket", &passed, sniffStatusUnknown},
		{"eligible due", sniff.DispositionEligible, "due", &passed, sniffStatusDue},
		{"eligible queued", sniff.DispositionEligible, "queued", &passed, sniffStatusQueued},
		{"ineligible", sniff.DispositionDrained, "overdue", &passed, sniffStatusInactive},
		{"fresh pass", sniff.DispositionEligible, "fresh_pass", &passed, sniffStatusOK},
	}
	for i, step := range ladder {
		got := sniffStatusFor(step.disposition, step.bucket, step.verdict)
		if got != step.want {
			t.Errorf("%s: status = %q, want %q", step.name, got, step.want)
		}
		if rank := sniffAttentionRank(got); rank != i {
			t.Errorf("%s: rank = %d, want %d", step.name, rank, i)
		}
	}
	if len(ladder) != len(sniffStatusOrder) {
		t.Errorf("ladder covers %d statuses, sniffStatusOrder has %d", len(ladder), len(sniffStatusOrder))
	}
	for _, status := range sniffStatusOrder {
		if _, ok := sniffStatusOptions[string(status)]; !ok {
			t.Errorf("status %q has no filter label", status)
		}
	}
	if len(sniffStatusOptions) != len(sniffStatusOrder) {
		t.Errorf("%d filter labels for %d statuses", len(sniffStatusOptions), len(sniffStatusOrder))
	}

	if got := sniffStatusFor(sniff.DispositionDrained, "overdue", &failed); got != sniffStatusFailed {
		t.Errorf("a drained node with a FAILED verdict = %q, want failed", got)
	}
	if got := sniffStatusFor(sniff.DispositionEligible, "some_future_bucket", nil); got != sniffStatusUnknown {
		t.Errorf("an unknown bucket = %q, want unknown, never a guess at its urgency", got)
	}
	if got := sniffStatusFor(sniff.DispositionWrongPartition, "not_applicable", nil); got != sniffStatusInactive {
		t.Errorf("structural ineligibility = %q, want inactive", got)
	}
	if sniffAttentionRank(sniffStatusOverdue) >= sniffRowsNeedingAttention || sniffAttentionRank(sniffStatusUnknown) < sniffRowsNeedingAttention {
		t.Error("highlight should cover exactly failed, missing and overdue; unknown sits right behind them")
	}
}

func TestSniffFormatAge(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC)
	cases := map[time.Duration]string{
		0:                               "0s ago",
		45 * time.Second:                "45s ago",
		12*time.Minute + 30*time.Second: "12m ago",
		3*time.Hour + 20*time.Minute:    "3h 20m ago",
		2*24*time.Hour + 4*time.Hour:    "2d 4h ago",
		-time.Minute:                    "0s ago",
	}
	for ago, want := range cases {
		if got := sniffFormatAge(now, now.Add(-ago)); got != want {
			t.Errorf("sniffFormatAge(%v) = %q, want %q", ago, got, want)
		}
	}
}

func TestSniffQueuedSinceFor(t *testing.T) {
	t.Parallel()
	updated := time.Date(2026, 9, 28, 10, 0, 0, 0, time.UTC)
	launched := updated.Add(-4 * time.Hour)
	key := sniff.NodeTestKey{Hostname: "node-1", TestName: "sniff_a"}
	queued := &sniff.NodeTestState{Hostname: "node-1", TestName: "sniff_a", Bucket: "queued", UpdatedAt: updated}

	withLaunch := sniffQueuedSinceFor(map[sniff.NodeTestKey]time.Time{key: launched})
	if got := withLaunch(queued); got == nil || !got.Equal(launched) {
		t.Errorf("queued pair with a launch on record: got %v, want the LAUNCHED time %v", got, launched)
	}
	withoutLaunch := sniffQueuedSinceFor(nil)
	if got := withoutLaunch(queued); got == nil || !got.Equal(updated) {
		t.Errorf("queued pair with no launch on record: got %v, want the row's updated_at %v", got, updated)
	}
	for _, bucket := range []string{"due", "overdue", "fresh_pass", "fresh_fail", "not_applicable", "some_future_bucket"} {
		s := &sniff.NodeTestState{Hostname: "node-1", TestName: "sniff_a", Bucket: bucket, UpdatedAt: updated}
		if got := withLaunch(s); got != nil {
			t.Errorf("bucket %q: got %v, want nil even with a launch on record", bucket, *got)
		}
	}
}

func TestSniffCadencesFromTick(t *testing.T) {
	t.Parallel()
	if got := sniffCadencesFromTick(nil); len(got) != 0 {
		t.Errorf("nil tick: got %v, want none", got)
	}
	// A tick written before the dispatcher recorded cadences has no tests key.
	if got := sniffCadencesFromTick(&sniff.DispatcherEvent{Details: map[string]any{"exit": "complete"}}); len(got) != 0 {
		t.Errorf("tick without tests: got %v, want none", got)
	}
	tick := &sniff.DispatcherEvent{Details: map[string]any{"tests": map[string]any{
		"sniff_a":   map[string]any{"min_run_lookback": "72h", "high_prio_lookback": "168h"},
		"broken":    map[string]any{"min_run_lookback": "soon", "high_prio_lookback": "168h"},
		"half":      map[string]any{"min_run_lookback": "72h"},
		"not_a_map": "72h",
	}}}
	got := sniffCadencesFromTick(tick)
	want := map[string]sniffTestCadence{"sniff_a": {Test: "sniff_a", DueAfter: 72 * time.Hour, OverdueAfter: 168 * time.Hour}}
	if len(got) != 1 || got["sniff_a"] != want["sniff_a"] {
		t.Errorf("cadences = %v, want only the well-formed entry %v", got, want)
	}
	if desc := got["sniff_a"].Describe(); desc != "due after 3d 0h, overdue after 7d 0h" {
		t.Errorf("Describe() = %q", desc)
	}
	legend := sniffCadenceLegend(map[string]sniffTestCadence{"b": {Test: "b"}, "a": {Test: "a"}})
	if legend[0].Test != "a" || legend[1].Test != "b" {
		t.Errorf("legend order = %v, want by test name", legend)
	}
}
