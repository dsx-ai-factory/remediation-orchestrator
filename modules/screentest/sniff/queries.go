// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sniff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

const (
	// MaxWriteBatchSize caps the rows sent in one multi-row write statement. A
	// dispatcher tick over a few thousand nodes with six tests can produce a
	// few thousand transition rows; chunking keeps each statement's parameter
	// arrays bounded rather than growing with fleet size.
	MaxWriteBatchSize = 500

	// MaxSnapshotRows bounds the full-snapshot read. Thousands of nodes times
	// six tests lands well under this; crossing it means the fleet grew past
	// what one unpaginated read per tick should carry, and the read fails loud
	// rather than getting quietly slower every month.
	MaxSnapshotRows = 100_000
)

// InsertDispatcherEvents appends events to the decision log and returns the
// generated ids in input order, so the caller can point NodeTestState rows at
// the event that changed them within the same transaction. Writes are chunked
// at MaxWriteBatchSize; pass a pgx.Tx as db when the batch must be atomic.
func InsertDispatcherEvents(ctx context.Context, db pgConn, events []*DispatcherEvent) ([]int64, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	ids := make([]int64, 0, len(events))
	offset := 0
	for chunk := range slices.Chunk(events, MaxWriteBatchSize) {
		occurredAts := make([]time.Time, len(chunk))
		workflowIDs := make([]string, len(chunk))
		runIDs := make([]string, len(chunk))
		hostnames := make([]*string, len(chunk))
		testNames := make([]*string, len(chunk))
		datacenterNodeIDs := make([]*string, len(chunk))
		eventTypes := make([]string, len(chunk))
		details := make([]string, len(chunk))
		orchestrationIDs := make([]*int64, len(chunk))
		for i, e := range chunk {
			occurredAts[i] = e.OccurredAt
			workflowIDs[i] = e.WorkflowID
			runIDs[i] = e.RunID
			hostnames[i] = e.Hostname
			testNames[i] = e.TestName
			datacenterNodeIDs[i] = e.DatacenterNodeID
			eventTypes[i] = string(e.EventType)
			orchestrationIDs[i] = e.OrchestrationID
			if e.Details == nil {
				details[i] = "{}"
			} else {
				b, err := json.Marshal(e.Details)
				if err != nil {
					return nil, fmt.Errorf("failed to marshal details for event %d: %w", offset+i, err)
				}
				details[i] = string(b)
			}
		}

		rows, err := db.Query(ctx, `
			INSERT INTO screentest_sniff_dispatcher_events
				(tenant_uuid, occurred_at, workflow_id, run_id, hostname, test_name,
				 datacenter_node_id, event_type, details, orchestration_id)
			SELECT @tenant_uuid, t.occurred_at, t.workflow_id, t.run_id, t.hostname, t.test_name,
			       t.datacenter_node_id, t.event_type, t.details::jsonb, t.orchestration_id
			FROM unnest(
				@occurred_ats::timestamptz[],
				@workflow_ids::text[],
				@run_ids::text[],
				@hostnames::text[],
				@test_names::text[],
				@datacenter_node_ids::text[],
				@event_types::text[],
				@details::text[],
				@orchestration_ids::bigint[]
			) WITH ORDINALITY
				AS t(occurred_at, workflow_id, run_id, hostname, test_name,
				     datacenter_node_id, event_type, details, orchestration_id, ord)
			ORDER BY t.ord
			RETURNING id
		`, pgx.NamedArgs{
			"tenant_uuid":         tenantUUID,
			"occurred_ats":        occurredAts,
			"workflow_ids":        workflowIDs,
			"run_ids":             runIDs,
			"hostnames":           hostnames,
			"test_names":          testNames,
			"datacenter_node_ids": datacenterNodeIDs,
			"event_types":         eventTypes,
			"details":             details,
			"orchestration_ids":   orchestrationIDs,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to insert dispatcher events at offset %d: %w", offset, err)
		}
		chunkIDs, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return nil, fmt.Errorf("failed to collect dispatcher event ids at offset %d: %w", offset, err)
		}
		if len(chunkIDs) != len(chunk) {
			return nil, fmt.Errorf("inserted %d dispatcher events at offset %d, expected %d", len(chunkIDs), offset, len(chunk))
		}
		// Pairing ids with events relies on two Postgres behaviours: ORDER BY
		// ord makes the statement insert rows in input order, and BIGSERIAL
		// assigns ids monotonically within one statement. Given both, sorting
		// puts the ids in input order whatever order RETURNING streamed them
		// back in. If the first ever stopped holding, the pairing would be
		// silently wrong and nothing at this layer could detect it.
		slices.Sort(chunkIDs)
		ids = append(ids, chunkIDs...)
		offset += len(chunk)
	}
	return ids, nil
}

// UpsertNodeTestStates writes the coverage snapshot rows, one per (node, test)
// pair. A batch must not contain the same pair twice; the duplicate is
// rejected up front so the outcome does not depend on where a chunk boundary
// falls (inside one statement ON CONFLICT errors, across two it would silently
// last-write-win). Rows whose content is unchanged are skipped entirely,
// updated_at included, so activity retries and steady-state ticks produce no
// dead tuples. Writes are chunked at MaxWriteBatchSize; pass a pgx.Tx as db
// when the batch must be atomic with the events it references.
func UpsertNodeTestStates(ctx context.Context, db pgConn, states []*NodeTestState) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	seen := make(map[NodeTestKey]struct{}, len(states))
	for _, s := range states {
		if _, dup := seen[s.Key()]; dup {
			return fmt.Errorf("duplicate (node, test) pair in batch: %s/%s", s.Hostname, s.TestName)
		}
		seen[s.Key()] = struct{}{}
	}

	for chunk := range slices.Chunk(states, MaxWriteBatchSize) {
		hostnames := make([]string, len(chunk))
		testNames := make([]string, len(chunk))
		datacenterNodeIDs := make([]*string, len(chunk))
		dispositions := make([]string, len(chunk))
		eligibilityReasons := make([]*string, len(chunk))
		buckets := make([]string, len(chunk))
		latestVerdicts := make([]*string, len(chunk))
		latestVerdictAts := make([]*time.Time, len(chunk))
		lastEventIDs := make([]*int64, len(chunk))
		for i, s := range chunk {
			hostnames[i] = s.Hostname
			testNames[i] = s.TestName
			datacenterNodeIDs[i] = s.DatacenterNodeID
			dispositions[i] = string(s.Disposition)
			eligibilityReasons[i] = s.EligibilityReason
			buckets[i] = s.Bucket
			if s.LatestVerdict != nil {
				v := string(*s.LatestVerdict)
				latestVerdicts[i] = &v
			}
			latestVerdictAts[i] = s.LatestVerdictAt
			lastEventIDs[i] = s.LastEventID
		}

		_, err := db.Exec(ctx, `
			INSERT INTO screentest_sniff_node_test_state AS s
				(tenant_uuid, hostname, test_name, datacenter_node_id, disposition,
				 eligibility_reason, bucket, latest_verdict, latest_verdict_at, last_event_id)
			SELECT @tenant_uuid, t.hostname, t.test_name, t.datacenter_node_id, t.disposition,
			       t.eligibility_reason, t.bucket, t.latest_verdict, t.latest_verdict_at, t.last_event_id
			FROM unnest(
				@hostnames::text[],
				@test_names::text[],
				@datacenter_node_ids::text[],
				@dispositions::text[],
				@eligibility_reasons::text[],
				@buckets::text[],
				@latest_verdicts::text[],
				@latest_verdict_ats::timestamptz[],
				@last_event_ids::bigint[]
			) AS t(hostname, test_name, datacenter_node_id, disposition,
			       eligibility_reason, bucket, latest_verdict, latest_verdict_at, last_event_id)
			ON CONFLICT (tenant_uuid, hostname, test_name) DO UPDATE SET
				datacenter_node_id = EXCLUDED.datacenter_node_id,
				disposition = EXCLUDED.disposition,
				eligibility_reason = EXCLUDED.eligibility_reason,
				bucket = EXCLUDED.bucket,
				latest_verdict = EXCLUDED.latest_verdict,
				latest_verdict_at = EXCLUDED.latest_verdict_at,
				last_event_id = EXCLUDED.last_event_id,
				updated_at = now()
			WHERE (s.datacenter_node_id, s.disposition, s.eligibility_reason, s.bucket,
			       s.latest_verdict, s.latest_verdict_at, s.last_event_id)
			      IS DISTINCT FROM
			      (EXCLUDED.datacenter_node_id, EXCLUDED.disposition, EXCLUDED.eligibility_reason, EXCLUDED.bucket,
			       EXCLUDED.latest_verdict, EXCLUDED.latest_verdict_at, EXCLUDED.last_event_id)
		`, pgx.NamedArgs{
			"tenant_uuid":         tenantUUID,
			"hostnames":           hostnames,
			"test_names":          testNames,
			"datacenter_node_ids": datacenterNodeIDs,
			"dispositions":        dispositions,
			"eligibility_reasons": eligibilityReasons,
			"buckets":             buckets,
			"latest_verdicts":     latestVerdicts,
			"latest_verdict_ats":  latestVerdictAts,
			"last_event_ids":      lastEventIDs,
		})
		if err != nil {
			return fmt.Errorf("failed to upsert node test states: %w", err)
		}
	}
	return nil
}

// GetNodeTestStates returns the tenant's full coverage snapshot keyed by
// (node, test). The coverage page reads this; the write activity uses
// GetNodeTestStatesByTestAndHosts instead, one chunk at a time. The read fails
// if the snapshot exceeds MaxSnapshotRows rather than returning a truncated
// map, since a partial diff would rewrite every missing row.
func GetNodeTestStates(ctx context.Context, db pgConn) (map[NodeTestKey]*NodeTestState, error) {
	return queryNodeTestStates(ctx, db, "", nil)
}

// GetNodeTestStatesByTestAndHosts returns the tenant's snapshot rows for one
// test and the given hosts, keyed by (node, test). The write activity runs
// once per (tick, test, chunk of hosts) and diffs against this, so each call
// reads exactly the rows it may rewrite. The primary key leads with hostname,
// so the read is an index lookup per host.
func GetNodeTestStatesByTestAndHosts(ctx context.Context, db pgConn, testName string, hostnames []string) (map[NodeTestKey]*NodeTestState, error) {
	if testName == "" {
		return nil, fmt.Errorf("test name is required")
	}
	if len(hostnames) == 0 {
		return map[NodeTestKey]*NodeTestState{}, nil
	}
	return queryNodeTestStates(ctx, db, testName, hostnames)
}

const nodeTestStateColumns = `hostname, test_name, datacenter_node_id, disposition, eligibility_reason,
		       bucket, latest_verdict, latest_verdict_at, last_event_id, created_at, updated_at`

// queryNodeTestStates reads snapshot rows for the tenant, narrowed to one test
// and a host list when given. The predicates are built rather than parameter
// tested inside SQL, so the planner sees a plain conjunction and can use the
// primary key.
func queryNodeTestStates(ctx context.Context, db pgConn, testName string, hostnames []string) (map[NodeTestKey]*NodeTestState, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	scope := "snapshot"
	args := pgx.NamedArgs{"tenant_uuid": tenantUUID, "limit": MaxSnapshotRows + 1}
	where := "WHERE tenant_uuid = @tenant_uuid"
	if testName != "" {
		scope = "snapshot for test " + testName
		args["test_name"] = testName
		where += " AND test_name = @test_name"
	}
	if len(hostnames) > 0 {
		args["hostnames"] = hostnames
		where += " AND hostname = ANY(@hostnames)"
	}

	rows, err := db.Query(ctx, `
		SELECT `+nodeTestStateColumns+`
		FROM screentest_sniff_node_test_state
		`+where+`
		LIMIT @limit`, args)
	if err != nil {
		return nil, fmt.Errorf("failed to query node test states: %w", err)
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[NodeTestState])
	if err != nil {
		return nil, fmt.Errorf("failed to read node test states: %w", err)
	}
	if len(collected) > MaxSnapshotRows {
		return nil, fmt.Errorf("node test state %s exceeds %d rows for tenant %s", scope, MaxSnapshotRows, tenantUUID)
	}

	states := make(map[NodeTestKey]*NodeTestState, len(collected))
	for _, s := range collected {
		states[s.Key()] = s
	}
	return states, nil
}

const dispatcherEventColumns = `id, created_at, occurred_at, workflow_id, run_id, hostname, test_name,
		       datacenter_node_id, event_type, details, orchestration_id`

// GetDispatcherEventsByIDs returns the tenant's events with the given ids,
// keyed by id. Ids the tenant does not own are absent from the result.
func GetDispatcherEventsByIDs(ctx context.Context, db pgConn, ids []int64) (map[int64]*DispatcherEvent, error) {
	if len(ids) == 0 {
		return map[int64]*DispatcherEvent{}, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := db.Query(ctx, `
		SELECT `+dispatcherEventColumns+`
		FROM screentest_sniff_dispatcher_events
		WHERE tenant_uuid = @tenant_uuid AND id = ANY(@ids)
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "ids": ids})
	if err != nil {
		return nil, fmt.Errorf("failed to query dispatcher events: %w", err)
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[DispatcherEvent])
	if err != nil {
		return nil, fmt.Errorf("failed to read dispatcher events: %w", err)
	}
	events := make(map[int64]*DispatcherEvent, len(collected))
	for _, e := range collected {
		events[e.ID] = e
	}
	return events, nil
}

// GetLatestLaunchTimes returns, for each given (node, test) pair, when the
// dispatcher last launched it: the occurred_at of the pair's newest LAUNCHED
// event at or after since. Pairs with no launch in that window are absent.
//
// Each pair is a LATERAL top-1 probe of the (tenant_uuid, hostname,
// occurred_at DESC) index: the walk starts at the host's newest event and
// stops at the first LAUNCHED for that test, and since bounds it from below,
// so the cost is the host's recent events rather than its whole history.
// Callers pass a since comfortably wider than the dispatcher's in-flight
// TTL, since a run older than that is relaunched rather than still queued.
func GetLatestLaunchTimes(ctx context.Context, db pgConn, pairs []NodeTestKey, since time.Time) (map[NodeTestKey]time.Time, error) {
	launches := make(map[NodeTestKey]time.Time, len(pairs))
	if len(pairs) == 0 {
		return launches, nil
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	hostnames := make([]string, len(pairs))
	testNames := make([]string, len(pairs))
	for i, pair := range pairs {
		hostnames[i] = pair.Hostname
		testNames[i] = pair.TestName
	}

	rows, err := db.Query(ctx, `
		SELECT p.hostname, p.test_name, l.occurred_at
		FROM unnest(@hostnames::text[], @test_names::text[]) AS p(hostname, test_name)
		CROSS JOIN LATERAL (
			SELECT e.occurred_at
			FROM screentest_sniff_dispatcher_events e
			WHERE e.tenant_uuid = @tenant_uuid
			  AND e.hostname = p.hostname
			  AND e.test_name = p.test_name
			  AND e.event_type = @event_type
			  AND e.occurred_at >= @since
			ORDER BY e.occurred_at DESC
			LIMIT 1
		) AS l
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID, "event_type": EventTypeLaunched, "since": since,
		"hostnames": hostnames, "test_names": testNames,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query latest launch times: %w", err)
	}
	type launchRow struct {
		Hostname   string    `db:"hostname"`
		TestName   string    `db:"test_name"`
		OccurredAt time.Time `db:"occurred_at"`
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[launchRow])
	if err != nil {
		return nil, fmt.Errorf("failed to read latest launch times: %w", err)
	}
	for _, r := range collected {
		launches[NodeTestKey{Hostname: r.Hostname, TestName: r.TestName}] = r.OccurredAt
	}
	return launches, nil
}

// GetTickSummaryEventID returns the id of the tenant's TICK_SUMMARY written by
// the given workflow run for the given tick, or 0 when there is none. A
// retried RecordTickSummary recognises its own earlier write through it:
// Temporal retries an activity with identical arguments, and one run records
// one summary per tick time, so the tuple names exactly one event. The
// (tenant_uuid, occurred_at) index serves the lookup.
func GetTickSummaryEventID(ctx context.Context, db pgConn, workflowID, runID string, occurredAt time.Time) (int64, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	var id int64
	err := db.QueryRow(ctx, `
		SELECT id
		FROM screentest_sniff_dispatcher_events
		WHERE tenant_uuid = @tenant_uuid AND event_type = @event_type
		  AND workflow_id = @workflow_id AND run_id = @run_id AND occurred_at = @occurred_at
		ORDER BY id
		LIMIT 1
	`, pgx.NamedArgs{
		"tenant_uuid": tenantUUID, "event_type": EventTypeTickSummary,
		"workflow_id": workflowID, "run_id": runID, "occurred_at": occurredAt,
	}).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("failed to look up tick summary: %w", err)
	}
	return id, nil
}

// GetLatestTickSummary returns the tenant's newest TICK_SUMMARY event, or nil
// when the dispatcher has never recorded one. The (tenant_uuid, occurred_at)
// index is walked backwards until a tick summary turns up, so the cost is the
// per-node events of the newest tick (thousands at most), not the log length.
// A partial index on the event type would make it one probe if that ever
// matters.
func GetLatestTickSummary(ctx context.Context, db pgConn) (*DispatcherEvent, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := db.Query(ctx, `
		SELECT `+dispatcherEventColumns+`
		FROM screentest_sniff_dispatcher_events
		WHERE tenant_uuid = @tenant_uuid AND event_type = @event_type
		ORDER BY occurred_at DESC
		LIMIT 1
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "event_type": EventTypeTickSummary})
	if err != nil {
		return nil, fmt.Errorf("failed to query latest tick summary: %w", err)
	}
	event, err := pgx.CollectExactlyOneRow(rows, pgx.RowToAddrOfStructByName[DispatcherEvent])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read latest tick summary: %w", err)
	}
	return event, nil
}
