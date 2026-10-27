// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package sniff holds the Go side of sniff testing. Today that is the
// dispatcher's decision log (screentest_sniff_dispatcher_events) and the
// per-(node, test) coverage snapshot it maintains
// (screentest_sniff_node_test_state). Both tables are written only by the
// dispatcher's write activity, in one transaction per tick, so the log and
// the snapshot cannot disagree. The coverage page reads the snapshot; the log
// answers "why is this pair in that state".
//
// Nodes are keyed by hostname, the identifier the dispatcher gets from Slurm
// for every candidate. A datacenter node id exists only for nodes the registry
// knows, and several dispositions are recorded for nodes it does not.
package sniff

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// EventType classifies a dispatcher decision. The values mirror the CHECK
// constraint on screentest_sniff_dispatcher_events.event_type.
type EventType string

const (
	// EventTypeLaunched records a test launch for a (node, test) pair.
	EventTypeLaunched EventType = "LAUNCHED"
	// EventTypeLaunchFailed records a launch attempt that errored before the
	// screentest orchestration existed.
	EventTypeLaunchFailed EventType = "LAUNCH_FAILED"
	// EventTypeDispositionChanged records a pair's disposition changing in
	// either direction: leaving the dispatchable set (drained, reserved,
	// missing from the registry, wrong partition, no GPU gres), returning to
	// it, or moving between ineligible reasons. The details carry "from" and
	// "to" plus the reason text, so one type covers the undrain an operator
	// looks for as well as the drain.
	EventTypeDispositionChanged EventType = "DISPOSITION_CHANGED"
	// EventTypeTickSummary is the one tick-scoped event per dispatcher tick,
	// carrying aggregate counts in the details: launched, held back by the
	// in-flight cap, in flight. It has no node or test. Cap declines live
	// here and not per pair, because the cap is a fleet condition: when it
	// saturates every due pair is declined at once, and which pairs those
	// were is already readable from the snapshot (eligible, due, not in
	// flight).
	EventTypeTickSummary EventType = "TICK_SUMMARY"
)

// Disposition says whether the dispatcher can dispatch to a (node, test) pair,
// and if not, why. The values mirror the CHECK constraint on
// screentest_sniff_node_test_state.disposition, which is a closed vocabulary:
// adding one is a schema change.
type Disposition string

const (
	DispositionEligible Disposition = "eligible"
	// DispositionDrained and DispositionReserved are the two ways
	// eligible_node in the dispatcher rejects a Slurm node: a bad
	// scontrol_state flag, or membership in an active reservation.
	DispositionDrained        Disposition = "drained"
	DispositionReserved       Disposition = "reserved"
	DispositionNotInRegistry  Disposition = "not-in-registry"
	DispositionNoGPUGres      Disposition = "no-gpu-gres"
	DispositionWrongPartition Disposition = "wrong-partition"
)

// Verdict is a real test outcome. Aborted attempts (UNKNOWN, SKIPPED,
// CANCELED) are not verdicts and never appear in the snapshot; coverage stays
// anchored on the last PASS or FAIL underneath them.
type Verdict string

const (
	VerdictPassed Verdict = "PASSED"
	VerdictFailed Verdict = "FAILED"
)

// DispatcherEvent is one row of the append-only decision log. Tenant scoping
// comes from the context at write time, not from the struct.
type DispatcherEvent struct {
	// ID and CreatedAt are populated by the database (BIGSERIAL and DEFAULT
	// now()); the insert ignores whatever the caller puts in them.
	ID         int64     `db:"id" json:"id"`
	CreatedAt  time.Time `db:"created_at" json:"created_at"`
	OccurredAt time.Time `db:"occurred_at" json:"occurred_at"`
	WorkflowID string    `db:"workflow_id" json:"workflow_id"`
	RunID      string    `db:"run_id" json:"run_id"`
	// Hostname and TestName are nil only on tick-scoped events
	// (EventTypeTickSummary) and set on every other event; the table's scope
	// CHECK enforces both directions.
	Hostname *string `db:"hostname" json:"hostname,omitempty"`
	TestName *string `db:"test_name" json:"test_name,omitempty"`
	// Set when the registry knows the node, nil otherwise.
	DatacenterNodeID *string   `db:"datacenter_node_id" json:"datacenter_node_id,omitempty"`
	EventType        EventType `db:"event_type" json:"event_type"`
	// Structured payload: reasons, counts, thresholds, measured values.
	Details map[string]any `db:"details" json:"details"`
	// Reserved for the screentest orchestration a LAUNCHED event started, the
	// same value as screentest_history.orchestration_id. Nothing sets it yet:
	// the dispatcher only sees the child workflow id at launch time (kept in
	// Details as workflow_id), and screentest_history.workflow_id joins that
	// to the orchestration. Stays nil until a reader needs it filled.
	OrchestrationID *int64 `db:"orchestration_id" json:"orchestration_id,omitempty"`
}

// NodeTestKey identifies one (node, test) pair within a tenant.
type NodeTestKey struct {
	Hostname string
	TestName string
}

// NodeTestState is one row of the coverage snapshot. Tenant scoping comes from
// the context at write time, not from the struct.
type NodeTestState struct {
	Hostname string `db:"hostname" json:"hostname"`
	TestName string `db:"test_name" json:"test_name"`
	// Set when the registry knows the node, nil otherwise.
	DatacenterNodeID  *string     `db:"datacenter_node_id" json:"datacenter_node_id,omitempty"`
	Disposition       Disposition `db:"disposition" json:"disposition"`
	EligibilityReason *string     `db:"eligibility_reason" json:"eligibility_reason,omitempty"`
	// Freshness bucket as classified by the dispatcher script, which owns the
	// taxonomy; the store treats it as opaque text.
	Bucket          string     `db:"bucket" json:"bucket"`
	LatestVerdict   *Verdict   `db:"latest_verdict" json:"latest_verdict,omitempty"`
	LatestVerdictAt *time.Time `db:"latest_verdict_at" json:"latest_verdict_at,omitempty"`
	// The event that last changed this row, for drill-down from state to log.
	LastEventID *int64 `db:"last_event_id" json:"last_event_id,omitempty"`
	// CreatedAt is when the dispatcher first saw the pair and UpdatedAt moves
	// on every content change. Both are set by the database and read-only
	// for callers.
	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

// Key returns the map key for this row.
func (s *NodeTestState) Key() NodeTestKey {
	return NodeTestKey{Hostname: s.Hostname, TestName: s.TestName}
}

// pgConn is satisfied by *pgx.Conn, *pgxpool.Pool and pgx.Tx, so the write
// activity can run every store call inside one transaction.
type pgConn interface {
	Exec(ctx context.Context, sql string, arguments ...interface{}) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, optionsAndArgs ...interface{}) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, optionsAndArgs ...interface{}) pgx.Row
}
