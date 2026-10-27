// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/activity"
)

// CoverageChunkMaxRows is the most observations one RecordCoverage call (one
// chunk of the tick) may carry. Nothing is cut off at this value: the
// dispatcher splits a larger fleet into several calls, and a call over the
// limit is rejected whole. The whole payload crosses the Temporal activity
// boundary, so this bounds the input against the payload size limit rather
// than against database cost (the store chunks its own writes at
// MaxWriteBatchSize underneath). A row is roughly 200 bytes on the wire, so
// this keeps a call under half a megabyte.
const CoverageChunkMaxRows = 2_000

// Activities writes the sniff dispatcher's coverage snapshot and decision log.
// The dispatcher calls RecordCoverage once per (tick, test, chunk of nodes)
// and RecordTickSummary once per tick. The diff against the stored snapshot
// happens here rather than in the dispatcher, which keeps the dispatcher
// stateless and makes a retried call after a committed transaction write
// nothing: dispositions diff against the rows it already wrote, and a launch
// whose event is already the pair's last event is recognised and skipped.
type Activities struct {
	pool *pgxpool.Pool
}

// NewActivities builds the activities over pool.
func NewActivities(pool *pgxpool.Pool) *Activities {
	return &Activities{pool: pool}
}

// CoverageRow is one (node, test) observation from a dispatcher tick.
type CoverageRow struct {
	Hostname string
	// Empty when the tick had no id for the node. The dispatcher fills it from
	// the status or from the one registry lookup it makes per tick, so the
	// activity does not ask the registry again; when the tick has none, the
	// previously stored id is kept.
	DatacenterNodeID  string
	Disposition       Disposition
	EligibilityReason string
	Bucket            string
	// LatestVerdict empty with LatestVerdictAt nil, or both set. A pointer
	// rather than a zero time, so a genuinely ancient verdict timestamp is
	// still a timestamp.
	LatestVerdict   Verdict
	LatestVerdictAt *time.Time
}

// LaunchOutcome is the result of one start_screen_test call this tick.
type LaunchOutcome struct {
	Hostname   string
	WorkflowID string
	RunID      string
	// Non-empty means the launch was rejected and is recorded as LAUNCH_FAILED.
	Error  string
	DryRun bool
}

// RecordCoverageArgs is one tick's observations for one test.
type RecordCoverageArgs struct {
	TestName string
	// The dispatcher's workflow time for the tick, so events record decision
	// time rather than write time.
	OccurredAt time.Time
	Rows       []CoverageRow
	Launches   []LaunchOutcome
}

// RecordCoverageResult reports what the call changed.
type RecordCoverageResult struct {
	EventsWritten int
	RowsWritten   int
}

// RecordTickSummaryArgs carries the tick-level counts for the TICK_SUMMARY event.
type RecordTickSummaryArgs struct {
	OccurredAt time.Time
	Details    map[string]any
}

// RecordTickSummaryResult returns the id of the TICK_SUMMARY event written.
type RecordTickSummaryResult struct {
	EventID int64
}

// RecordCoverage upserts the snapshot rows for one test and one chunk of hosts
// and appends the events the tick implies, in one transaction. It reads back
// only the rows for the hosts it was handed, so a fleet split across several
// calls is read once in total. A DISPOSITION_CHANGED event is
// written only when a stored row's disposition differs from the new one; a
// pair seen for the first time gets a row and no event, its created_at being
// the first-seen marker. LAUNCHED and LAUNCH_FAILED come from Launches. Rows
// whose content is unchanged are not written at all.
func (a *Activities) RecordCoverage(ctx context.Context, args RecordCoverageArgs) (*RecordCoverageResult, error) {
	if err := validateCoverageArgs(args); err != nil {
		return nil, err
	}
	workflowID, runID := workflowIdentity(ctx)

	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin sniff coverage transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	hostnames := make([]string, len(args.Rows))
	for i, row := range args.Rows {
		hostnames[i] = row.Hostname
	}
	current, err := GetNodeTestStatesByTestAndHosts(ctx, tx, args.TestName, hostnames)
	if err != nil {
		return nil, err
	}

	states := make([]*NodeTestState, len(args.Rows))
	changed := make([]bool, len(args.Rows))
	rowIndex := make(map[string]int, len(args.Rows))
	var events []*DispatcherEvent
	// eventRow[i] is the index into states whose last_event_id the i-th event
	// becomes.
	var eventRow []int

	for i, row := range args.Rows {
		rowIndex[row.Hostname] = i
		prev := current[NodeTestKey{Hostname: row.Hostname, TestName: args.TestName}]
		state := stateFromRow(args.TestName, row, prev)
		states[i] = state
		changed[i] = prev == nil || stateContentDiffers(prev, state)

		if prev != nil && prev.Disposition != state.Disposition {
			events = append(events, &DispatcherEvent{
				OccurredAt:       args.OccurredAt,
				WorkflowID:       workflowID,
				RunID:            runID,
				Hostname:         &state.Hostname,
				TestName:         &state.TestName,
				DatacenterNodeID: state.DatacenterNodeID,
				EventType:        EventTypeDispositionChanged,
				Details: map[string]any{
					"from":   string(prev.Disposition),
					"to":     string(state.Disposition),
					"reason": state.EligibilityReason,
				},
			})
			eventRow = append(eventRow, i)
		}
	}

	// A Temporal retry after the commit re-sends the same launches. The
	// disposition diff is idempotent on its own; launches are not, so a launch
	// whose event is already the pair's last event (same tick, same outcome)
	// is skipped rather than written twice.
	lastEvents, err := a.lastEventsOfLaunchedNodeTests(ctx, tx, current, args)
	if err != nil {
		return nil, err
	}

	// Launches after disposition changes, so a pair that was undrained and
	// launched in the same tick points at the launch as its last event.
	for _, launch := range args.Launches {
		i := rowIndex[launch.Hostname]
		state := states[i]
		if prev := current[state.Key()]; prev != nil && prev.LastEventID != nil &&
			isSameLaunch(lastEvents[*prev.LastEventID], launch, args.OccurredAt) {
			continue
		}
		event := &DispatcherEvent{
			OccurredAt:       args.OccurredAt,
			WorkflowID:       workflowID,
			RunID:            runID,
			Hostname:         &state.Hostname,
			TestName:         &state.TestName,
			DatacenterNodeID: state.DatacenterNodeID,
			EventType:        EventTypeLaunched,
			Details: map[string]any{
				"workflow_id": launch.WorkflowID,
				"run_id":      launch.RunID,
				"dry_run":     launch.DryRun,
			},
		}
		if launch.Error != "" {
			event.EventType = EventTypeLaunchFailed
			event.Details = map[string]any{"error": launch.Error, "dry_run": launch.DryRun}
		}
		events = append(events, event)
		eventRow = append(eventRow, i)
	}

	ids, err := InsertDispatcherEvents(ctx, tx, events)
	if err != nil {
		return nil, err
	}
	for k, i := range eventRow {
		id := ids[k]
		states[i].LastEventID = &id
		changed[i] = true
	}

	toWrite := make([]*NodeTestState, 0, len(states))
	for i, state := range states {
		if changed[i] {
			toWrite = append(toWrite, state)
		}
	}
	if err := UpsertNodeTestStates(ctx, tx, toWrite); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit sniff coverage transaction: %w", err)
	}

	if activity.IsActivity(ctx) {
		activity.GetLogger(ctx).Info("recorded sniff coverage",
			"test_name", args.TestName, "rows", len(args.Rows), "rows_written", len(toWrite),
			"events_written", len(ids), "workflow_id", workflowID)
	}
	return &RecordCoverageResult{EventsWritten: len(ids), RowsWritten: len(toWrite)}, nil
}

// RecordTickSummary appends the one tick-scoped event for a dispatcher tick.
// Fleet-wide facts (how many pairs the in-flight cap held back, how many
// nodes each filter removed) live in its details rather than on per-pair
// events. Temporal may retry the activity after the insert committed, so a
// summary this run already wrote for the same tick is handed back rather
// than written twice; attempts run one at a time, so the check needs no lock.
func (a *Activities) RecordTickSummary(ctx context.Context, args RecordTickSummaryArgs) (*RecordTickSummaryResult, error) {
	if args.OccurredAt.IsZero() {
		return nil, fmt.Errorf("occurred_at is required")
	}
	workflowID, runID := workflowIdentity(ctx)
	existing, err := GetTickSummaryEventID(ctx, a.pool, workflowID, runID, args.OccurredAt)
	if err != nil {
		return nil, err
	}
	if existing != 0 {
		if activity.IsActivity(ctx) {
			activity.GetLogger(ctx).Info("sniff tick summary already recorded", "event_id", existing, "workflow_id", workflowID)
		}
		return &RecordTickSummaryResult{EventID: existing}, nil
	}
	ids, err := InsertDispatcherEvents(ctx, a.pool, []*DispatcherEvent{{
		OccurredAt: args.OccurredAt,
		WorkflowID: workflowID,
		RunID:      runID,
		EventType:  EventTypeTickSummary,
		Details:    args.Details,
	}})
	if err != nil {
		return nil, err
	}
	if activity.IsActivity(ctx) {
		activity.GetLogger(ctx).Info("recorded sniff tick summary", "event_id", ids[0], "workflow_id", workflowID)
	}
	return &RecordTickSummaryResult{EventID: ids[0]}, nil
}

// lastEventsOfLaunchedNodeTests fetches the event each launched (node, test) row
// currently points at, so a retried launch can be recognised.
func (a *Activities) lastEventsOfLaunchedNodeTests(ctx context.Context, db pgConn, current map[NodeTestKey]*NodeTestState, args RecordCoverageArgs) (map[int64]*DispatcherEvent, error) {
	var ids []int64
	for _, launch := range args.Launches {
		prev := current[NodeTestKey{Hostname: launch.Hostname, TestName: args.TestName}]
		if prev != nil && prev.LastEventID != nil {
			ids = append(ids, *prev.LastEventID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return GetDispatcherEventsByIDs(ctx, db, ids)
}

// isSameLaunch reports whether event already records launch for the same tick:
// same decision time, same outcome, same child ids or the same rejection.
func isSameLaunch(event *DispatcherEvent, launch LaunchOutcome, occurredAt time.Time) bool {
	if event == nil || !event.OccurredAt.Equal(occurredAt) {
		return false
	}
	if launch.Error != "" {
		return event.EventType == EventTypeLaunchFailed && event.Details["error"] == launch.Error
	}
	return event.EventType == EventTypeLaunched &&
		event.Details["workflow_id"] == launch.WorkflowID && event.Details["run_id"] == launch.RunID
}

// workflowIdentity returns the calling workflow's ids when running as a
// Temporal activity, and empty strings otherwise (direct calls in tests).
func workflowIdentity(ctx context.Context) (workflowID, runID string) {
	if activity.IsActivity(ctx) {
		exec := activity.GetInfo(ctx).WorkflowExecution
		return exec.ID, exec.RunID
	}
	return "", ""
}

// stateFromRow builds the snapshot row for one observation. The datacenter
// node id is the tick's, else whatever was stored before: a node the registry
// has stopped answering for still had that id.
func stateFromRow(testName string, row CoverageRow, prev *NodeTestState) *NodeTestState {
	state := &NodeTestState{
		Hostname:    row.Hostname,
		TestName:    testName,
		Disposition: row.Disposition,
		Bucket:      row.Bucket,
	}
	switch {
	case row.DatacenterNodeID != "":
		state.DatacenterNodeID = &row.DatacenterNodeID
	case prev != nil:
		state.DatacenterNodeID = prev.DatacenterNodeID
	}
	if row.EligibilityReason != "" {
		state.EligibilityReason = &row.EligibilityReason
	}
	switch {
	case row.LatestVerdict != "":
		verdict := row.LatestVerdict
		state.LatestVerdict = &verdict
		state.LatestVerdictAt = row.LatestVerdictAt
	case prev != nil:
		// The tick sees one event per pair, so a RUNNING or infra-error latest
		// event hides the verdict under it rather than retracting it. Coverage
		// stays anchored on the last real verdict, as the schema promises.
		state.LatestVerdict = prev.LatestVerdict
		state.LatestVerdictAt = prev.LatestVerdictAt
	}
	if prev != nil {
		state.LastEventID = prev.LastEventID
	}
	return state
}

// stateContentDiffers compares the columns the upsert writes, so the Go-side
// diff and the SQL IS DISTINCT FROM guard agree on what counts as a change.
func stateContentDiffers(prev, next *NodeTestState) bool {
	return !equalPtr(prev.DatacenterNodeID, next.DatacenterNodeID) ||
		prev.Disposition != next.Disposition ||
		!equalPtr(prev.EligibilityReason, next.EligibilityReason) ||
		prev.Bucket != next.Bucket ||
		!equalPtr(prev.LatestVerdict, next.LatestVerdict) ||
		!equalTimePtr(prev.LatestVerdictAt, next.LatestVerdictAt)
}

// equalPtr treats two nils as equal and a nil against a value as different.
func equalPtr[T comparable](a, b *T) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// equalTimePtr is equalPtr for times, which compare with Equal rather than ==.
func equalTimePtr(a, b *time.Time) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && a.Equal(*b))
}

func validateCoverageArgs(args RecordCoverageArgs) error {
	if args.TestName == "" {
		return fmt.Errorf("test name is required")
	}
	if args.OccurredAt.IsZero() {
		return fmt.Errorf("occurred_at is required")
	}
	if len(args.Rows) > CoverageChunkMaxRows {
		return fmt.Errorf("%d rows exceeds the %d row limit for one coverage chunk", len(args.Rows), CoverageChunkMaxRows)
	}
	seen := make(map[string]struct{}, len(args.Rows))
	for i, row := range args.Rows {
		switch {
		case row.Hostname == "":
			return fmt.Errorf("row %d: hostname is required", i)
		case !validDisposition(row.Disposition):
			return fmt.Errorf("row %d (%s): unknown disposition %q", i, row.Hostname, row.Disposition)
		case row.Bucket == "":
			return fmt.Errorf("row %d (%s): bucket is required", i, row.Hostname)
		case (row.LatestVerdict == "") != (row.LatestVerdictAt == nil):
			return fmt.Errorf("row %d (%s): latest_verdict and latest_verdict_at must be set together", i, row.Hostname)
		case row.LatestVerdict != "" && row.LatestVerdict != VerdictPassed && row.LatestVerdict != VerdictFailed:
			return fmt.Errorf("row %d (%s): %q is not a verdict", i, row.Hostname, row.LatestVerdict)
		}
		if _, dup := seen[row.Hostname]; dup {
			return fmt.Errorf("row %d: duplicate hostname %s", i, row.Hostname)
		}
		seen[row.Hostname] = struct{}{}
	}
	launched := make(map[string]struct{}, len(args.Launches))
	for i, launch := range args.Launches {
		if _, ok := seen[launch.Hostname]; !ok {
			return fmt.Errorf("launch %d: hostname %s has no row in this tick", i, launch.Hostname)
		}
		// The retry dedupe keys on the pair's last event, so a second launch
		// for one host in the same call could never be recognised on replay.
		if _, dup := launched[launch.Hostname]; dup {
			return fmt.Errorf("launch %d: duplicate hostname %s", i, launch.Hostname)
		}
		launched[launch.Hostname] = struct{}{}
		if launch.Error == "" && launch.WorkflowID == "" {
			return fmt.Errorf("launch %d (%s): needs a workflow_id or an error", i, launch.Hostname)
		}
	}
	return nil
}

func validDisposition(d Disposition) bool {
	switch d {
	case DispositionEligible, DispositionDrained, DispositionReserved,
		DispositionNotInRegistry, DispositionNoGPUGres, DispositionWrongPartition:
		return true
	}
	return false
}
