-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Sniff dispatcher coverage tables. The dispatcher itself stays stateless: one
-- bulk activity per tick appends decision events and upserts the per-(node, test)
-- snapshot in a single transaction, so the log and the snapshot cannot disagree.
-- The coverage page reads only the snapshot; the event log answers "why is this
-- pair in that state" and feeds nothing else.
--
-- Both tables key nodes by hostname, not datacenter node id. The dispatcher's
-- candidate set comes from Slurm as hostnames, and several of the dispositions
-- it records (not-in-registry, no-gpu-gres, wrong-partition) are decided before
-- or without a registry lookup, so a datacenter node id does not exist for them.
-- datacenter_node_id is carried as an attribute wherever the registry knows it.

CREATE TABLE screentest_sniff_dispatcher_events (
    id          BIGSERIAL,
    tenant_uuid UUID        NOT NULL,   -- no DEFAULT: an omitted tenant must fail loud
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When the dispatcher made the decision, not when the row landed.
    occurred_at TIMESTAMPTZ NOT NULL,
    -- The dispatcher tick workflow that produced the event.
    workflow_id TEXT        NOT NULL,
    run_id      TEXT        NOT NULL,
    -- NULL only on tick-scoped events; the scope check below binds the shape.
    hostname           TEXT,
    test_name          TEXT,
    -- Set when the registry knows the node. NULL for tick-scoped events and
    -- for nodes the registry has no row for.
    datacenter_node_id TEXT,
    event_type  TEXT        NOT NULL
        CONSTRAINT screentest_sniff_dispatcher_events_event_type_check
        CHECK (event_type IN ('LAUNCHED', 'LAUNCH_FAILED', 'DISPOSITION_CHANGED', 'TICK_SUMMARY')),
    -- Structured payload: reasons, counts, thresholds, measured values. Values
    -- are recorded from the first write because they cannot be backfilled.
    -- Fleet-wide facts such as the in-flight cap holding back due pairs are
    -- counts on the TICK_SUMMARY row, not per-pair events. DISPOSITION_CHANGED
    -- carries "from" and "to" here, so a drain and the undrain that follows are
    -- the same event type read in opposite directions.
    details     JSONB       NOT NULL DEFAULT '{}'::jsonb,
    -- Reserved for the screentest orchestration a LAUNCHED event started, the
    -- same value as screentest_history.orchestration_id. Nothing writes it yet:
    -- the dispatcher only sees the child workflow id at launch time (kept in
    -- details as workflow_id), and screentest_history.workflow_id joins that to
    -- the orchestration. Stays NULL until a reader needs it filled.
    orchestration_id BIGINT,
    CONSTRAINT screentest_sniff_dispatcher_events_pkey
        PRIMARY KEY (tenant_uuid, id),
    -- Tick-scoped events carry no node at all; node-scoped events carry a
    -- hostname and a test. datacenter_node_id is optional on both sides.
    CONSTRAINT screentest_sniff_dispatcher_events_scope_check
        CHECK (
            CASE WHEN event_type = 'TICK_SUMMARY'
                 THEN hostname IS NULL AND test_name IS NULL AND datacenter_node_id IS NULL
                 ELSE hostname IS NOT NULL AND test_name IS NOT NULL
            END
        )
);

COMMENT ON TABLE screentest_sniff_dispatcher_events IS 'Append-only log of sniff dispatcher decisions, one row per (node, test) decision plus one TICK_SUMMARY per tick. Written only by the dispatcher write activity, atomically with screentest_sniff_node_test_state - do not write either table directly.';

-- Node drill-down: the timeline of decisions for one node, keyed the same way
-- the snapshot is.
CREATE INDEX idx_screentest_sniff_dispatcher_events_node_timeline
    ON screentest_sniff_dispatcher_events (tenant_uuid, hostname, occurred_at DESC);
-- Tick timeline: dispatcher activity over time, gap detection.
CREATE INDEX idx_screentest_sniff_dispatcher_events_timeline
    ON screentest_sniff_dispatcher_events (tenant_uuid, occurred_at DESC);

CREATE TABLE screentest_sniff_node_test_state (
    tenant_uuid        UUID NOT NULL,  -- no DEFAULT: an omitted tenant must fail loud
    hostname           TEXT NOT NULL,
    test_name          TEXT NOT NULL,
    -- Set when the registry knows the node, NULL otherwise (see the header).
    datacenter_node_id TEXT,
    -- Closed vocabulary on purpose, unlike bucket below: the coverage page
    -- groups and filters on disposition, so adding one is a deliberate schema
    -- change and the dispatcher must not emit a value that is not listed here.
    disposition        TEXT NOT NULL
        CONSTRAINT screentest_sniff_node_test_state_disposition_check
        CHECK (disposition IN ('eligible', 'drained', 'reserved', 'not-in-registry',
                               'no-gpu-gres', 'wrong-partition')),
    -- Free-text detail behind the disposition, e.g. the drain reason.
    eligibility_reason TEXT,
    -- Freshness bucket as classified by the dispatcher. Deliberately no CHECK:
    -- the bucket taxonomy is owned by the dispatcher script, and a closed list
    -- here would take a schema migration for every taxonomy change (the
    -- enum-to-text conversion in migration 222 exists for the same reason).
    bucket             TEXT NOT NULL,
    -- Last real verdict. Aborted attempts (UNKNOWN, SKIPPED, CANCELED) never
    -- land here; coverage stays anchored on the last PASS or FAIL underneath.
    latest_verdict     TEXT
        CONSTRAINT screentest_sniff_node_test_state_latest_verdict_check
        CHECK (latest_verdict IN ('PASSED', 'FAILED')),
    latest_verdict_at  TIMESTAMPTZ,
    -- The event that last changed this row, for drill-down from state to log.
    last_event_id      BIGINT,
    -- When the dispatcher first saw this pair. Never updated by the upsert.
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Moves only when the row content changes (the upsert skips no-op rows).
    -- A healthy pair still churns through buckets every cadence period, so a
    -- row untouched for much longer than its test cadence means the dispatcher
    -- has stopped seeing this pair.
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT screentest_sniff_node_test_state_pkey
        PRIMARY KEY (tenant_uuid, hostname, test_name),
    CONSTRAINT screentest_sniff_node_test_state_verdict_pair_check
        CHECK ((latest_verdict IS NULL) = (latest_verdict_at IS NULL)),
    -- SET NULL on the event column only: losing the drill-down link when event
    -- retention arrives must not delete or invalidate the coverage row, and
    -- tenant_uuid has to stay put.
    CONSTRAINT screentest_sniff_node_test_state_last_event_id_fkey
        FOREIGN KEY (tenant_uuid, last_event_id)
        REFERENCES screentest_sniff_dispatcher_events (tenant_uuid, id)
        ON DELETE SET NULL (last_event_id)
);

COMMENT ON TABLE screentest_sniff_node_test_state IS 'Current sniff coverage snapshot, one row per (node, test) pair, upserted by the dispatcher write activity atomically with screentest_sniff_dispatcher_events - do not write either table directly. The coverage page reads this table only.';

-- Referencing side of the FK. Postgres indexes only the referenced side, and
-- without this every event delete under retention scans the snapshot.
CREATE INDEX idx_screentest_sniff_node_test_state_last_event
    ON screentest_sniff_node_test_state (tenant_uuid, last_event_id);
-- The write activity reads one test's rows per call. The primary key leads
-- with hostname, so without this every per-test read walks the tenant's whole
-- snapshot.
CREATE INDEX idx_screentest_sniff_node_test_state_by_test
    ON screentest_sniff_node_test_state (tenant_uuid, test_name);

---- create above / drop below ----

-- State first: it holds the FK into the events table.
DROP TABLE IF EXISTS screentest_sniff_node_test_state;
DROP TABLE IF EXISTS screentest_sniff_dispatcher_events;
