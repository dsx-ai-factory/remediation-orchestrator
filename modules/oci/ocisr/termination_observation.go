// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocisr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// The clock lives in the database rather than in workflow state so a cancelled or
// restarted workflow keeps the observations it has already verified.
type terminationObservationStore struct {
	pool *pgxpool.Pool
	// now is replaceable so tests can check the future-timestamp rule without sleeping.
	now func() time.Time
}

// The leading underscore reserves this collection: the kv module rejects it, so scripts
// cannot overwrite observation rows.
const terminationObservationCollection = "_oci-termination-observations"

// invalidArgument marks a caller error so Temporal returns it to the script instead of
// retrying the activity with the same arguments until ScheduleToClose.
func invalidArgument(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), "InvalidArgument", err)
}

const maxInstanceIDLength = 256

// Identities are used as storage keys, so
// whitespace or control characters can only indicate a caller bug.
func validInstanceID(id string) error {
	if id == "" || len(id) > maxInstanceIDLength || strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return invalidArgument(errors.New("a valid instance identity is required"))
	}
	return nil
}

type observeTerminationArgs struct {
	InstanceID string
	State      string
	ObservedAt string
}
type observeTerminationResult struct {
	ElapsedSeconds float64
	FirstSeen      string
}

const (
	observationGap     = 30 * time.Minute
	maxObservationSkew = 5 * time.Minute
)

// UNKNOWN is accepted so a failed or unavailable read resets the 24-hour clock
// instead of leaving a gap that could later be mistaken for continuous observation.
var observableStates = map[string]bool{
	"MOVING": true, "PROVISIONING": true, "RUNNING": true, "STARTING": true, "STOPPING": true,
	"STOPPED": true, "CREATING_IMAGE": true, "TERMINATING": true, "TERMINATED": true, "UNKNOWN": true,
}

type terminationObservation struct {
	State     string
	FirstSeen time.Time
	LastSeen  time.Time
}

// Plain string fields avoid tagged structs, which the public projection treats as a
// private surface. Zero times are left out so the empty row inserted before the first
// read decodes to an observation with no clock.
func (o terminationObservation) encode() ([]byte, error) {
	m := map[string]string{"state": o.State}
	if !o.FirstSeen.IsZero() {
		m["first_seen"] = o.FirstSeen.UTC().Format(time.RFC3339Nano)
	}
	if !o.LastSeen.IsZero() {
		m["last_seen"] = o.LastSeen.UTC().Format(time.RFC3339Nano)
	}
	return json.Marshal(m)
}

func decodeTerminationObservation(raw []byte) (terminationObservation, error) {
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		return terminationObservation{}, err
	}
	o := terminationObservation{State: m["state"]}
	var err error
	if v := m["first_seen"]; v != "" {
		if o.FirstSeen, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return terminationObservation{}, err
		}
	}
	if v := m["last_seen"]; v != "" {
		if o.LastSeen, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return terminationObservation{}, err
		}
	}
	return o, nil
}

// Only an uninterrupted run of TERMINATING observations keeps the clock. Any
// other state, including UNKNOWN, or a gap over observationGap restarts it, so
// missing evidence can delay an escalation but never create one.
func nextTerminationObservation(previous terminationObservation, state string, now time.Time) terminationObservation {
	since := previous.FirstSeen
	if state != "TERMINATING" {
		since = time.Time{}
	} else if previous.State != "TERMINATING" || since.IsZero() || now.Sub(previous.LastSeen) > observationGap {
		since = now
	}
	return terminationObservation{State: state, FirstSeen: since, LastSeen: now}
}

// The clock belongs to the immutable resource, not to one workflow or pattern.
// Cancellation and restarts must not lose the already verified observations.
func (j *terminationObservationStore) Observe(ctx context.Context, args observeTerminationArgs) (*observeTerminationResult, error) {
	if err := validInstanceID(args.InstanceID); err != nil {
		return nil, err
	}
	if !observableStates[args.State] {
		return nil, invalidArgument(fmt.Errorf("unsupported lifecycle state %q", args.State))
	}
	now, err := time.Parse(time.RFC3339Nano, args.ObservedAt)
	if err != nil {
		return nil, invalidArgument(fmt.Errorf("invalid observation timestamp: %w", err))
	}
	now = now.UTC()
	clock := j.now
	if clock == nil {
		clock = time.Now
	}
	// A future timestamp would make every later real observation look stale
	// and freeze the clock, so it is rejected instead of stored.
	if now.After(clock().Add(maxObservationSkew)) {
		return nil, invalidArgument(errors.New("observation timestamp is in the future"))
	}
	if j.pool == nil {
		return nil, errors.New("termination observation database is not configured")
	}
	id := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	params := pgx.NamedArgs{"tenant": id, "collection": terminationObservationCollection, "instance": args.InstanceID}
	tx, err := j.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin termination observation transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, `INSERT INTO kv_stores (tenant_uuid,collection,key,value) VALUES (@tenant,@collection,@instance,'{}'::jsonb) ON CONFLICT (tenant_uuid,collection,key) DO NOTHING`, params)
	if err != nil {
		return nil, fmt.Errorf("insert termination observation row: %w", err)
	}
	rows, err := tx.Query(ctx, `SELECT value FROM kv_stores WHERE tenant_uuid=@tenant AND collection=@collection AND key=@instance FOR UPDATE`, params)
	if err != nil {
		return nil, fmt.Errorf("lock termination observation row: %w", err)
	}
	raw, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[[]byte])
	if err != nil {
		return nil, fmt.Errorf("read termination observation row: %w", err)
	}
	previous, err := decodeTerminationObservation(raw)
	if err != nil {
		return nil, fmt.Errorf("decode termination observation: %w", err)
	}
	result := &observeTerminationResult{}
	if !previous.LastSeen.IsZero() && now.Before(previous.LastSeen) {
		if err = tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit unchanged termination observation: %w", err)
		}
		return result, nil
	}
	next := nextTerminationObservation(previous, args.State, now)
	since := next.FirstSeen
	raw, err = next.encode()
	if err != nil {
		return nil, fmt.Errorf("encode termination observation: %w", err)
	}
	params["value"] = string(raw)
	_, err = tx.Exec(ctx, `UPDATE kv_stores SET value=@value::jsonb,updated_at=now() WHERE tenant_uuid=@tenant AND collection=@collection AND key=@instance`, params)
	if err != nil {
		return nil, fmt.Errorf("update termination observation row: %w", err)
	}
	if err = tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit termination observation: %w", err)
	}
	if !since.IsZero() {
		result.ElapsedSeconds = now.Sub(since).Seconds()
		result.FirstSeen = since.Format(time.RFC3339Nano)
	}
	return result, nil
}
