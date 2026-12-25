// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"context"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestStandaloneEpisodeStore(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	other := tenantcontext.WithTenantUUIDInContext(t.Context(), "22222222-2222-2222-2222-222222222222")
	observed := 0
	store := NewStore(pool, func(context.Context, *historysdk.Record) { observed++ })
	when := time.Now().UTC().Truncate(time.Microsecond)
	var opening *historysdk.Record
	for _, tenantCtx := range []context.Context{ctx, other} {
		if err := store.BatchInsert(tenantCtx, []*historysdk.Record{
			{Hostname: "node-001", EventType: ENTERED_BREAKFIX, OccurredAt: when},
			{Hostname: "node-001", EventType: ASSIGNED_TO_PROVIDER, OccurredAt: when.Add(time.Minute), Tags: map[string]string{"ticket": "TICKET-1", "resolved": "false"}},
		}); err != nil {
			t.Fatal(err)
		}
		events, err := store.CurrentBreakfixEvents(tenantCtx, "node-001")
		if err != nil || len(events) != 2 || events[0].BreakfixID == 0 || events[0].BreakfixID != events[1].BreakfixID {
			t.Fatalf("episode association: events=%+v error=%v", events, err)
		}
		if owner := CurrentOwnershipEvent(events); owner != events[1] {
			t.Fatalf("owner=%+v, want the opening assignment", owner)
		}
		if opening == nil {
			opening = events[1]
		} else if opening.BreakfixID == events[1].BreakfixID {
			t.Fatal("separate tenants shared an episode")
		}
	}
	// A new episode must not capture a late receipt for the older assignment.
	if err := store.InsertLegacy(ctx, &historysdk.Record{Hostname: "node-001", EventType: ENTERED_BREAKFIX, OccurredAt: when.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.CloseTicket(ctx, opening.ID, when.Add(3*time.Minute), "resolved"); err != nil {
			t.Fatal(err)
		}
	}
	episodes, err := store.EventsByBreakfixIDs(ctx, []int{opening.BreakfixID})
	if err != nil || len(episodes[opening.BreakfixID]) != 3 {
		t.Fatalf("old episode receipts=%+v error=%v", episodes, err)
	}
	if observed != 6 {
		t.Fatalf("observed %d write attempts, want six including one resolution", observed)
	}
	current, err := store.CurrentBreakfixEvents(ctx, "node-001")
	if err != nil || len(current) != 1 || current[0].BreakfixID == opening.BreakfixID {
		t.Fatalf("new current episode=%+v error=%v", current, err)
	}
	if err = store.CloseBreakfix(ctx, current[0].BreakfixID, when.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	current, err = store.CurrentBreakfixEvents(ctx, "node-001")
	if err != nil || len(current) != 0 {
		t.Fatalf("closed episode fell back to an older episode: events=%+v error=%v", current, err)
	}
	otherEvents, err := store.CurrentBreakfixEvents(other, "node-001")
	if err != nil || len(otherEvents) != 2 {
		t.Fatalf("another tenant's episode changed: events=%+v error=%v", otherEvents, err)
	}
}

func TestEpisodeWritesRespectCallerTransaction(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	store := NewStore(tx, nil)
	if err = store.InsertLegacy(ctx, &historysdk.Record{Hostname: "node-001", EventType: ENTERED_BREAKFIX}); err != nil {
		t.Fatal(err)
	}
	events, err := store.CurrentBreakfixEvents(ctx, "node-001")
	if err != nil || len(events) != 1 || events[0].BreakfixID == 0 {
		t.Fatalf("transaction cannot read its episode: events=%+v error=%v", events, err)
	}
	if err = tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := historysdk.NewStore(pool).TotalCount(ctx); err != nil || count != 0 {
		t.Fatalf("episode escaped rollback: count=%d error=%v", count, err)
	}
}
