// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"cmp"
	"context"
	"fmt"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sniff"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const sniffCoverageBasePath = "/screen-test/sniff-coverage"

const sniffCoverageTableID = "screentest-sniff-coverage-table"

// sniffTickStaleAfter is how long without a TICK_SUMMARY before the page says
// so. The dispatcher ticks every 15 minutes; three missed ticks is past any
// single slow tick or worker restart.
const sniffTickStaleAfter = 45 * time.Minute

// sniffLaunchLookback bounds how far back the page looks for a queued pair's
// launch. The dispatcher relaunches a run it has not heard from within its
// lost-run TTL (ten days by default), so a launch older than this cannot be
// the one still in flight; the bound keeps the lookup to recent events.
const sniffLaunchLookback = 30 * 24 * time.Hour

// Column ids double as the row map keys and the filter_<id> parameters.
const (
	sniffColNode        = "node"
	sniffColNodeID      = "node_id"
	sniffColAttention   = "attn"
	sniffColTest        = "test"
	sniffColDisposition = "disposition"
	sniffColReason      = "reason"
	sniffColBucket      = "bucket"
	sniffColQueuedSince = "queued_since"
	sniffColVerdict     = "verdict"
	sniffColVerdictAge  = "verdict_age"
	sniffColUpdated     = "updated"
)

// sniffVerdictNone is the verdict filter value for pairs that never reported.
const sniffVerdictNone = "none"

// Freshness buckets as the sniff dispatcher names them. The dispatcher owns
// this vocabulary and the store keeps the column as opaque text, so a value
// this page does not know still renders as itself and reads as `unknown`.
const (
	sniffBucketQueued        = "queued"
	sniffBucketFreshPass     = "fresh_pass"
	sniffBucketFreshFail     = "fresh_fail"
	sniffBucketDue           = "due"
	sniffBucketOverdue       = "overdue"
	sniffBucketNotApplicable = "not_applicable"
)

var sniffDispositionOptions = map[string]string{
	string(sniff.DispositionEligible):       "Eligible",
	string(sniff.DispositionDrained):        "Drained",
	string(sniff.DispositionReserved):       "Reserved",
	string(sniff.DispositionNotInRegistry):  "Not in registry",
	string(sniff.DispositionNoGPUGres):      "No GPU GRES",
	string(sniff.DispositionWrongPartition): "Wrong partition",
}

var sniffBucketOptions = map[string]string{
	sniffBucketQueued:        "Queued",
	sniffBucketFreshPass:     "Fresh pass",
	sniffBucketFreshFail:     "Fresh fail",
	sniffBucketDue:           "Due",
	sniffBucketOverdue:       "Overdue",
	sniffBucketNotApplicable: "Not applicable",
}

var sniffVerdictOptions = map[string]string{
	string(sniff.VerdictPassed): "Passed",
	string(sniff.VerdictFailed): "Failed",
	sniffVerdictNone:            "None yet",
}

// sniffStatus is the page's one word summary of a (node, test) pair, folded
// from disposition, bucket and verdict. It is the Status column's value and
// filter parameter, and its position in sniffStatusOrder is the attention rank.
type sniffStatus string

const (
	sniffStatusFailed   sniffStatus = "failed"
	sniffStatusMissing  sniffStatus = "missing"
	sniffStatusOverdue  sniffStatus = "overdue"
	sniffStatusUnknown  sniffStatus = "unknown"
	sniffStatusDue      sniffStatus = "due"
	sniffStatusQueued   sniffStatus = "queued"
	sniffStatusInactive sniffStatus = "inactive"
	sniffStatusOK       sniffStatus = "ok"
)

// sniffStatusOrder lists statuses by how much they need a person, most first:
// a failure whatever the bucket says, then the registry discrepancy, then the
// eligible pairs by how far behind they are, then the nodes the tick cannot
// test right now, and last everything fresh.
var sniffStatusOrder = []sniffStatus{
	sniffStatusFailed,
	sniffStatusMissing,
	sniffStatusOverdue,
	// A bucket this page has no name for sits right behind the attention
	// group: the vocabulary has drifted and someone should see that, but the
	// page cannot claim to know how urgent the row is.
	sniffStatusUnknown,
	sniffStatusDue,
	sniffStatusQueued,
	sniffStatusInactive,
	sniffStatusOK,
}

var sniffStatusOptions = map[string]string{
	string(sniffStatusFailed):   "Failed",
	string(sniffStatusMissing):  "Missing",
	string(sniffStatusOverdue):  "Overdue",
	string(sniffStatusUnknown):  "Unknown",
	string(sniffStatusDue):      "Due",
	string(sniffStatusQueued):   "Queued",
	string(sniffStatusInactive): "Inactive",
	string(sniffStatusOK):       "OK",
}

func sniffStatusFor(disposition sniff.Disposition, bucket string, verdict *sniff.Verdict) sniffStatus {
	switch {
	case verdict != nil && *verdict == sniff.VerdictFailed:
		return sniffStatusFailed
	case disposition == sniff.DispositionNotInRegistry:
		return sniffStatusMissing
	case disposition != sniff.DispositionEligible:
		return sniffStatusInactive
	}
	switch bucket {
	case sniffBucketFreshFail:
		// Normally caught by the verdict check above; kept so a fresh_fail
		// row whose verdict column lags a tick still reads as a failure.
		return sniffStatusFailed
	case sniffBucketOverdue:
		return sniffStatusOverdue
	case sniffBucketQueued:
		return sniffStatusQueued
	case sniffBucketFreshPass:
		return sniffStatusOK
	case sniffBucketDue:
		return sniffStatusDue
	default:
		// A bucket the dispatcher added before this page learned it. Saying
		// "due" would assert an urgency the page does not know.
		return sniffStatusUnknown
	}
}

// sniffAttentionRank is the status's position in sniffStatusOrder, so the
// label and the order can never disagree.
func sniffAttentionRank(status sniffStatus) int {
	return slices.Index(sniffStatusOrder, status)
}

// sniffRowsNeedingAttention is the rank below which a row is highlighted:
// failures, registry gaps and eligible pairs that are overdue.
const sniffRowsNeedingAttention = 3

func sniffStateStatus(s *sniff.NodeTestState) sniffStatus {
	return sniffStatusFor(s.Disposition, s.Bucket, s.LatestVerdict)
}

func sniffStateRank(s *sniff.NodeTestState) int {
	return sniffAttentionRank(sniffStateStatus(s))
}

// handleSniffCoverage renders the node by test snapshot the sniff dispatcher
// writes every tick, one row per pair, with the dispatcher's own freshness
// line above it so a silent dispatcher cannot pass for a healthy fleet.
func (m *Module) handleSniffCoverage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// Read the snapshot once per request so the table's filter, sort and page
	// callbacks all see the same rows; a second read mid-request could shift
	// the page boundaries under a concurrent dispatcher tick.
	statesByKey, err := sniff.GetNodeTestStates(ctx, m.pool)
	if err != nil {
		m.logger.Error("failed to read sniff coverage snapshot", "error", err)
		http.Error(w, "Failed to read sniff coverage", http.StatusInternalServerError)
		return
	}
	lastTick, err := sniff.GetLatestTickSummary(ctx, m.pool)
	if err != nil {
		m.logger.Error("failed to read latest sniff tick summary", "error", err)
		http.Error(w, "Failed to read sniff coverage", http.StatusInternalServerError)
		return
	}
	// Every sort below ends in the (hostname, test) key, so the map's order
	// never shows through and sorting here would be wasted work.
	states := slices.Collect(maps.Values(statesByKey))
	now := time.Now()

	launches, err := sniff.GetLatestLaunchTimes(ctx, m.pool, sniffQueuedPairs(states), now.Add(-sniffLaunchLookback))
	if err != nil {
		m.logger.Error("failed to read sniff launch times", "error", err)
		http.Error(w, "Failed to read sniff coverage", http.StatusInternalServerError)
		return
	}
	cadences := sniffCadencesFromTick(lastTick)
	table, err := newSniffCoverageTable(states, now, cadences, sniffQueuedSinceFor(launches))
	if err != nil {
		m.logger.Error("failed to create sniff coverage table", "error", err)
		http.Error(w, "Failed to create sniff coverage table", http.StatusInternalServerError)
		return
	}
	pageRenderer := func(tableHTML template.HTML, r *http.Request) ([]byte, error) {
		return htmlutil.RenderTemplateBytes(r.Context(), templateFS, "templates/screen_test_sniff_coverage.html", htmlutil.MapPage{
			"Title":     "Sniff Coverage",
			"Table":     tableHTML,
			"Freshness": sniffFreshnessFor(lastTick, now),
			"Cadences":  sniffCadenceLegend(cadences),
		})
	}
	table.CreateHandler(pageRenderer)(w, r)
}

// sniffFreshness is the page header's account of the dispatcher itself.
type sniffFreshness struct {
	HasTick     bool
	Stale       bool
	LastTickAge string
	// LastTickAt is rendered through the layout's renderTime, which shows it
	// in the viewer's timezone like every other timestamp on the site.
	LastTickAt time.Time
	StaleAfter string
}

func sniffFreshnessFor(lastTick *sniff.DispatcherEvent, now time.Time) sniffFreshness {
	f := sniffFreshness{StaleAfter: sniffFormatCoarseDuration(sniffTickStaleAfter)}
	if lastTick == nil {
		return f
	}
	f.HasTick = true
	f.Stale = now.Sub(lastTick.OccurredAt) > sniffTickStaleAfter
	f.LastTickAge = sniffFormatAge(now, lastTick.OccurredAt)
	f.LastTickAt = lastTick.OccurredAt
	return f
}

// sniffTestCadence is the yardstick a test's ages are read against: a pair
// is due once its verdict is older than DueAfter and overdue past
// OverdueAfter. The dispatcher records both per test on every tick summary.
type sniffTestCadence struct {
	Test         string
	DueAfter     time.Duration
	OverdueAfter time.Duration
}

// sniffCadencesFromTick reads the per-test cadences off the newest tick's
// details. Ticks written before the dispatcher recorded them, and entries it
// cannot parse, simply yield no cadence, so the page degrades to today's
// behaviour rather than failing.
func sniffCadencesFromTick(lastTick *sniff.DispatcherEvent) map[string]sniffTestCadence {
	cadences := make(map[string]sniffTestCadence)
	if lastTick == nil {
		return cadences
	}
	tests, ok := lastTick.Details["tests"].(map[string]any)
	if !ok {
		return cadences
	}
	for name, raw := range tests {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		due, dueOK := entry["min_run_lookback"].(string)
		overdue, overdueOK := entry["high_prio_lookback"].(string)
		if !dueOK || !overdueOK {
			continue
		}
		dueAfter, err := time.ParseDuration(due)
		if err != nil {
			continue
		}
		overdueAfter, err := time.ParseDuration(overdue)
		if err != nil {
			continue
		}
		cadences[name] = sniffTestCadence{Test: name, DueAfter: dueAfter, OverdueAfter: overdueAfter}
	}
	return cadences
}

// sniffCadenceLegend orders the cadences by test name for the header line.
func sniffCadenceLegend(cadences map[string]sniffTestCadence) []sniffTestCadence {
	legend := slices.Collect(maps.Values(cadences))
	slices.SortFunc(legend, func(a, b sniffTestCadence) int { return cmp.Compare(a.Test, b.Test) })
	return legend
}

func (c sniffTestCadence) Describe() string {
	return fmt.Sprintf("due after %s, overdue after %s", sniffFormatCoarseDuration(c.DueAfter), sniffFormatCoarseDuration(c.OverdueAfter))
}

// formatSniffTestCell puts the test's cadence in the cell's tooltip, so an
// age on the same row can be read against it without leaving the row.
func formatSniffTestCell(cadences map[string]sniffTestCadence) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		name, ok := value.(string)
		if !ok || name == "" {
			return template.HTML("-")
		}
		cadence, known := cadences[name]
		if !known {
			return template.HTML(template.HTMLEscapeString(name))
		}
		return template.HTML(fmt.Sprintf(`<span title="%s">%s</span>`,
			template.HTMLEscapeString(cadence.Describe()), template.HTMLEscapeString(name)))
	}
}

func newSniffCoverageTable(states []*sniff.NodeTestState, now time.Time, cadences map[string]sniffTestCadence, queuedSince sniffQueuedSinceFn) (*htmlutil.Table, error) {
	return htmlutil.NewTable(htmlutil.TableOptions{
		ID:               sniffCoverageTableID,
		BasePath:         sniffCoverageBasePath,
		EmptyPlaceholder: "No sniff coverage rows yet. The dispatcher writes them on its first full tick.",
		Columns: []htmlutil.Column{
			{
				ID: sniffColNode, Header: "Node", Pinned: true, Sortable: true, Filterable: true, MinWidth: "20ch",
				Href: sniffNodeHref,
			},
			{ID: sniffColNodeID, Header: "Node ID", HiddenByDefault: true, MinWidth: "16ch", ShowCopyButtonWithFullContentTooltip: true},
			{
				ID: sniffColAttention, Header: "Status", Sortable: true, Filterable: true, FilterType: "select",
				HeaderHTML: template.HTML(`<span title="Sorting ranks rows by attention: failures first, then registry gaps, then the most overdue">Status</span>`),
				// Wide enough for the header to survive the sort and filter icons.
				EnumOptions: sniffStatusOptions, Width: "170px", CopyValue: sniffStatusCopyValue,
			},
			{
				ID: sniffColTest, Header: "Test", Sortable: true, Filterable: true, FilterType: "select",
				EnumOptions: sniffTestOptions(states), MinWidth: "14ch",
			},
			{
				ID: sniffColDisposition, Header: "Disposition", Sortable: true, Filterable: true, FilterType: "select",
				EnumOptions: sniffDispositionOptions, Width: "150px",
			},
			{ID: sniffColReason, Header: "Reason", WrapContent: true, MinWidth: "18ch"},
			{
				ID: sniffColBucket, Header: "Bucket", Sortable: true, Filterable: true, FilterType: "select",
				EnumOptions: sniffBucketOptionsFor(states), Width: "150px",
			},
			{ID: sniffColQueuedSince, Header: "Queued Since", Sortable: true, Width: "130px", CopyValue: sniffTimeCopyValue},
			{
				ID: sniffColVerdict, Header: "Latest Verdict", Filterable: true, FilterType: "select",
				EnumOptions: sniffVerdictOptions, Width: "130px", CopyValue: sniffVerdictCopyValue,
			},
			{ID: sniffColVerdictAge, Header: "Verdict Age", Sortable: true, Width: "130px", CopyValue: sniffTimeCopyValue},
			{ID: sniffColUpdated, Header: "Last Change", Sortable: true, HiddenByDefault: true, Width: "130px", CopyValue: sniffTimeCopyValue},
		},
		FieldFormatters: map[string]htmlutil.FieldFormatter{
			sniffColAttention:   formatSniffStatusCell,
			sniffColTest:        formatSniffTestCell(cadences),
			sniffColDisposition: formatSniffDispositionCell,
			sniffColBucket:      formatSniffBucketCell,
			sniffColVerdict:     formatSniffVerdictCell,
			sniffColQueuedSince: formatSniffAgeCell(now),
			sniffColVerdictAge:  formatSniffAgeCell(now),
			sniffColUpdated:     formatSniffAgeCell(now),
		},
		RowClassFormatter: func(row any, _ []any) string {
			fields, ok := row.(map[string]any)
			if !ok {
				return ""
			}
			if attention, ok := fields["attention"].(bool); ok && attention {
				return "sniff-coverage-attention"
			}
			return ""
		},
		DefaultSort:      &htmlutil.SortOption{Column: sniffColAttention, Direction: htmlutil.SortAsc},
		ExtraQueryParams: []string{tenant.QueryParam},
	}, htmlutil.FuncDataProvider(func(_ context.Context, req htmlutil.TableRequest) (htmlutil.TableData, error) {
		return sniffCoverageTableData(states, req, queuedSince), nil
	}))
}

// sniffCoverageTableData filters, orders and pages the snapshot in memory.
// The snapshot is bounded by the store's row cap and the default order is a
// derived rank rather than a column, so the database gains nothing here.
func sniffCoverageTableData(states []*sniff.NodeTestState, req htmlutil.TableRequest, queuedSince sniffQueuedSinceFn) htmlutil.TableData {
	matching := make([]*sniff.NodeTestState, 0, len(states))
	for _, s := range states {
		if sniffStateMatches(s, req.Filters) {
			matching = append(matching, s)
		}
	}
	sortSniffStates(matching, req.SortColumn, req.SortDir, queuedSince)
	// Page before building row maps, so a request costs one map per row shown
	// rather than one per row in the snapshot.
	total := len(matching)
	pageSize := max(req.PageSize, 1)
	start := min((max(req.Page, 1)-1)*pageSize, total)
	end := min(start+pageSize, total)
	rows := make([]any, 0, end-start)
	for _, s := range matching[start:end] {
		rows = append(rows, sniffCoverageRow(s, queuedSince))
	}
	return htmlutil.TableData{Rows: rows, TotalItems: total}
}

func sniffStateMatches(s *sniff.NodeTestState, filters map[string]string) bool {
	if want := strings.ToLower(strings.TrimSpace(filters[sniffColNode])); want != "" && !strings.Contains(strings.ToLower(s.Hostname), want) {
		return false
	}
	if want := filters[sniffColAttention]; want != "" && string(sniffStateStatus(s)) != want {
		return false
	}
	if want := filters[sniffColTest]; want != "" && s.TestName != want {
		return false
	}
	if want := filters[sniffColDisposition]; want != "" && string(s.Disposition) != want {
		return false
	}
	if want := filters[sniffColBucket]; want != "" && s.Bucket != want {
		return false
	}
	switch want := filters[sniffColVerdict]; want {
	case "":
	case sniffVerdictNone:
		if s.LatestVerdict != nil {
			return false
		}
	default:
		if s.LatestVerdict == nil || string(*s.LatestVerdict) != want {
			return false
		}
	}
	return true
}

func compareSniffStateKey(a, b *sniff.NodeTestState) int {
	return cmp.Or(cmp.Compare(a.Hostname, b.Hostname), cmp.Compare(a.TestName, b.TestName))
}

// sortSniffStates orders in place. The two age columns sort as ages, so
// ascending puts the most recent first and pairs with no time at all last
// in either direction; the status column and the default sort by attention.
func sortSniffStates(states []*sniff.NodeTestState, column string, dir htmlutil.SortDirection, queuedSince sniffQueuedSinceFn) {
	sign := 1
	if dir == htmlutil.SortDesc {
		sign = -1
	}
	compareByAttention := func(a, b *sniff.NodeTestState) int {
		return cmp.Or(sign*cmp.Compare(sniffStateRank(a), sniffStateRank(b)), compareSniffStateKey(a, b))
	}
	var compare func(a, b *sniff.NodeTestState) int
	switch column {
	case sniffColAttention:
		compare = compareByAttention
	case sniffColBucket:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(sign*cmp.Compare(a.Bucket, b.Bucket), compareSniffStateKey(a, b))
		}
	case sniffColNode:
		compare = func(a, b *sniff.NodeTestState) int { return sign * compareSniffStateKey(a, b) }
	case sniffColTest:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(sign*cmp.Compare(a.TestName, b.TestName), compareSniffStateKey(a, b))
		}
	case sniffColDisposition:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(sign*cmp.Compare(string(a.Disposition), string(b.Disposition)), compareSniffStateKey(a, b))
		}
	case sniffColVerdictAge:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(compareAges(a.LatestVerdictAt, b.LatestVerdictAt, sign), compareSniffStateKey(a, b))
		}
	case sniffColQueuedSince:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(compareAges(queuedSince(a), queuedSince(b), sign), compareSniffStateKey(a, b))
		}
	case sniffColUpdated:
		compare = func(a, b *sniff.NodeTestState) int {
			return cmp.Or(compareAges(&a.UpdatedAt, &b.UpdatedAt, sign), compareSniffStateKey(a, b))
		}
	default:
		// An unrecognised sort column falls back to the attention order.
		compare = compareByAttention
	}
	slices.SortStableFunc(states, compare)
}

// compareAges orders two optional instants as ages: the newer one is the
// smaller age. Missing values sort last whichever way the column is sorted.
func compareAges(a, b *time.Time, sign int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return sign * b.Compare(*a)
}

// sniffQueuedSinceFn answers when a pair entered the queue, nil for pairs
// that are not queued.
type sniffQueuedSinceFn func(*sniff.NodeTestState) *time.Time

// sniffQueuedPairs lists the pairs in flight, the only ones whose launch time
// the page shows.
func sniffQueuedPairs(states []*sniff.NodeTestState) []sniff.NodeTestKey {
	var pairs []sniff.NodeTestKey
	for _, s := range states {
		if s.Bucket == sniffBucketQueued {
			pairs = append(pairs, s.Key())
		}
	}
	return pairs
}

// sniffQueuedSinceFor reads a queued pair's launch moment from its newest
// LAUNCHED event. A pair with no launch on record (event retention, or a
// snapshot seeded by hand) falls back to the row's updated_at, which is the
// launch tick as long as nothing else about the row has changed since. Nil
// for every other bucket, so the column reads empty rather than repeating
// Last Change.
func sniffQueuedSinceFor(launches map[sniff.NodeTestKey]time.Time) sniffQueuedSinceFn {
	return func(s *sniff.NodeTestState) *time.Time {
		if s.Bucket != sniffBucketQueued {
			return nil
		}
		if at, ok := launches[s.Key()]; ok {
			return &at
		}
		return &s.UpdatedAt
	}
}

func sniffCoverageRow(s *sniff.NodeTestState, queuedSince sniffQueuedSinceFn) map[string]any {
	status := sniffStateStatus(s)
	row := map[string]any{
		sniffColNode:        s.Hostname,
		sniffColNodeID:      "",
		sniffColAttention:   string(status),
		sniffColTest:        s.TestName,
		sniffColDisposition: s.Disposition,
		sniffColReason:      "",
		sniffColBucket:      s.Bucket,
		sniffColQueuedSince: queuedSince(s),
		sniffColVerdict:     s.LatestVerdict,
		sniffColVerdictAge:  s.LatestVerdictAt,
		sniffColUpdated:     &s.UpdatedAt,
		"attention":         sniffAttentionRank(status) < sniffRowsNeedingAttention,
	}
	if s.DatacenterNodeID != nil {
		row[sniffColNodeID] = *s.DatacenterNodeID
	}
	if s.EligibilityReason != nil {
		row[sniffColReason] = *s.EligibilityReason
	}
	return row
}

// sniffTestOptions lists the tests present in the snapshot, so the filter
// follows whatever SNIFF_TESTS the tenant's dispatcher runs.
func sniffTestOptions(states []*sniff.NodeTestState) map[string]string {
	options := make(map[string]string)
	for _, s := range states {
		options[s.TestName] = s.TestName
	}
	return options
}

func sniffNodeHref(row any) string {
	fields, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	hostname, ok := fields[sniffColNode].(string)
	if !ok || hostname == "" {
		return ""
	}
	return "/screen-test/node/" + url.PathEscape(shortHostname(hostname))
}

func sniffBadge(status, label string) template.HTML {
	return template.HTML(fmt.Sprintf(`<nve-badge status="%s">%s</nve-badge>`,
		template.HTMLEscapeString(status), template.HTMLEscapeString(label)))
}

// sniffBucketOptionsFor is the known buckets with their labels plus whatever
// else the snapshot carries, so a bucket the dispatcher adds is filterable
// before this page learns its name.
func sniffBucketOptionsFor(states []*sniff.NodeTestState) map[string]string {
	options := maps.Clone(sniffBucketOptions)
	for _, s := range states {
		if _, known := options[s.Bucket]; !known && s.Bucket != "" {
			options[s.Bucket] = s.Bucket
		}
	}
	return options
}

// The CSV export and the copy button read cells through CopyValue; the
// pointer-typed cells need it to come out as text rather than an address.
func sniffVerdictCopyValue(value any) string {
	verdict, ok := value.(*sniff.Verdict)
	if !ok || verdict == nil {
		return ""
	}
	return string(*verdict)
}

func sniffTimeCopyValue(value any) string {
	at, ok := value.(*time.Time)
	if !ok || at == nil {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

// sniffStatusCopyValue exports the display label; the key is this page's own
// vocabulary and means nothing in a spreadsheet.
func sniffStatusCopyValue(value any) string {
	key, ok := value.(string)
	if !ok {
		return ""
	}
	if label := sniffStatusOptions[key]; label != "" {
		return label
	}
	return key
}

func formatSniffStatusCell(value any) template.HTML {
	key, ok := value.(string)
	if !ok || key == "" {
		return template.HTML("-")
	}
	badgeStatus := "unknown"
	switch sniffStatus(key) {
	case sniffStatusFailed:
		badgeStatus = "failed"
	case sniffStatusMissing, sniffStatusOverdue:
		badgeStatus = "danger"
	case sniffStatusDue:
		badgeStatus = "warning"
	case sniffStatusQueued:
		badgeStatus = "running"
	case sniffStatusOK:
		badgeStatus = "success"
	}
	return sniffBadge(badgeStatus, sniffStatusCopyValue(key))
}

func formatSniffDispositionCell(value any) template.HTML {
	disposition, ok := value.(sniff.Disposition)
	if !ok {
		return template.HTML("-")
	}
	label := sniffDispositionOptions[string(disposition)]
	if label == "" {
		label = string(disposition)
	}
	status := "unknown"
	switch disposition {
	case sniff.DispositionEligible:
		status = "success"
	case sniff.DispositionDrained, sniff.DispositionReserved:
		status = "warning"
	case sniff.DispositionNotInRegistry:
		status = "danger"
	}
	return sniffBadge(status, label)
}

func formatSniffBucketCell(value any) template.HTML {
	bucket, ok := value.(string)
	if !ok || bucket == "" {
		return template.HTML("-")
	}
	label := sniffBucketOptions[bucket]
	if label == "" {
		label = bucket
	}
	status := "unknown"
	switch bucket {
	case sniffBucketFreshPass:
		status = "success"
	case sniffBucketFreshFail:
		status = "failed"
	case sniffBucketOverdue:
		status = "danger"
	case sniffBucketDue:
		status = "warning"
	case sniffBucketQueued:
		status = "running"
	}
	return sniffBadge(status, label)
}

func formatSniffVerdictCell(value any) template.HTML {
	verdict, ok := value.(*sniff.Verdict)
	if !ok || verdict == nil {
		return template.HTML("-")
	}
	status := "success"
	if *verdict == sniff.VerdictFailed {
		status = "failed"
	}
	label := sniffVerdictOptions[string(*verdict)]
	if label == "" {
		label = string(*verdict)
	}
	return sniffBadge(status, label)
}

// formatSniffAgeCell shows how long ago, with the exact instant in the
// tooltip; `now` is fixed per request so every cell on a page agrees.
func formatSniffAgeCell(now time.Time) htmlutil.FieldFormatter {
	return func(value any) template.HTML {
		at, ok := value.(*time.Time)
		if !ok || at == nil {
			return template.HTML("-")
		}
		return template.HTML(fmt.Sprintf(`<span title="%s">%s</span>`,
			template.HTMLEscapeString(at.UTC().Format(time.RFC3339)), template.HTMLEscapeString(sniffFormatAge(now, *at))))
	}
}

// sniffFormatAge renders how long ago t was, coarse enough to scan down a
// column: "45s ago", "12m ago", "3h 20m ago", "2d 4h ago".
func sniffFormatAge(now, t time.Time) string {
	return sniffFormatCoarseDuration(now.Sub(t)) + " ago"
}

func sniffFormatCoarseDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd %dh", int(d.Hours())/24, int(d.Hours())%24)
	}
}
