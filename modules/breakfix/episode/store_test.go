// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestBatchInsertValidatesBeforeTransaction(t *testing.T) {
	// An absent database ensures validation never reaches Begin or writes a prefix.
	store := NewStore(nil, nil)
	for index := range 3 {
		t.Run(fmt.Sprintf("nil at index %d", index), func(t *testing.T) {
			records := []*historysdk.Record{{}, {}, {}}
			records[index] = nil
			err := store.BatchInsert(t.Context(), records)
			want := fmt.Sprintf("history record at index %d is required", index)
			if err == nil || err.Error() != want {
				t.Fatalf("BatchInsert() error=%v, want %q before opening a transaction", err, want)
			}
		})
	}
	for _, records := range [][]*historysdk.Record{nil, {}} {
		if err := store.BatchInsert(t.Context(), records); err != nil {
			t.Fatalf("empty batch must remain a no-op: %v", err)
		}
	}
}

func TestTicketResolutionCompatibility(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	store := NewStore(pool, nil)
	ctx := t.Context()
	when := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, tt := range []struct {
		name         string
		tags         map[string]string
		laterReceipt bool
		wantResolved bool
		wantReceipt  bool
	}{
		{name: "legacy closed assignment", tags: map[string]string{"status": "CLOSED"}, wantResolved: true},
		{name: "legacy lowercase status", tags: map[string]string{"status": "closed"}, wantResolved: true},
		{name: "empty resolved uses status", tags: map[string]string{"resolved": "", "status": "CLOSED"}, wantResolved: true},
		{name: "case insensitive resolved", tags: map[string]string{"resolved": "TRUE", "status": "OPEN"}, wantResolved: true, wantReceipt: true},
		{name: "explicit false overrides closed status", tags: map[string]string{"resolved": "false", "status": "CLOSED"}},
		{name: "open assignment", tags: map[string]string{"status": "OPEN"}},
		{name: "later legacy receipt", tags: map[string]string{"resolved": "false", "status": "OPEN"}, laterReceipt: true, wantResolved: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			hostname := fmt.Sprintf("node-%03d", i)
			tags := maps.Clone(tt.tags)
			tags["ticket"], tags["reason"] = "TICKET-1", "original reason"
			if err := store.BatchInsert(ctx, []*historysdk.Record{
				{Hostname: hostname, EventType: ENTERED_BREAKFIX, OccurredAt: when},
				{Hostname: hostname, EventType: ASSIGNED_TO_PROVIDER, OccurredAt: when.Add(time.Minute), Tags: tags},
			}); err != nil {
				t.Fatal(err)
			}
			events, err := store.CurrentBreakfixEvents(ctx, hostname)
			if err != nil || len(events) != 2 {
				t.Fatalf("opening events=%+v error=%v", events, err)
			}
			opening := events[1]
			if tt.laterReceipt {
				if _, err = historysdk.NewStore(pool).Append(ctx, &historysdk.Record{
					Hostname: hostname, EventType: ASSIGNED_TO_PROVIDER, BreakfixID: opening.BreakfixID,
					OccurredAt: when.Add(2 * time.Minute), Tags: map[string]string{"ticket": "TICKET-1", "status": "CLOSED", "reason": "original resolution"},
				}); err != nil {
					t.Fatal(err)
				}
				events, err = store.CurrentBreakfixEvents(ctx, hostname)
				if err != nil {
					t.Fatal(err)
				}
			}
			if owner := CurrentOwnershipEvent(events); (owner == nil) != tt.wantResolved {
				t.Fatalf("owner=%+v, want resolved=%v", owner, tt.wantResolved)
			}
			before := events
			if err = store.CloseTicket(ctx, opening.ID, when.Add(3*time.Minute), "new resolution"); err != nil {
				t.Fatal(err)
			}
			events, err = store.CurrentBreakfixEvents(ctx, hostname)
			if err != nil {
				t.Fatal(err)
			}
			wantCount := len(before)
			if !tt.wantReceipt {
				wantCount++
			}
			if len(events) != wantCount || !reflect.DeepEqual(before, events[:len(before)]) {
				t.Fatalf("CloseTicket changed existing history or added a duplicate: events=%+v, want %d records", events, wantCount)
			}
			if !tt.wantReceipt && events[len(events)-1].Tags["resolved"] != "true" {
				t.Fatalf("CloseTicket did not append an explicit resolution: %+v", events)
			}
			if err = store.CloseTicket(ctx, opening.ID, when.Add(3*time.Minute), "new resolution"); err != nil {
				t.Fatal(err)
			}
			retried, retryErr := store.CurrentBreakfixEvents(ctx, hostname)
			if retryErr != nil || !reflect.DeepEqual(events, retried) {
				t.Fatalf("CloseTicket retry changed history: events=%+v error=%v", retried, retryErr)
			}
			before = events
			if err = store.CloseBreakfix(ctx, opening.BreakfixID, when.Add(4*time.Minute)); err != nil {
				t.Fatal(err)
			}
			_, events, err = historysdk.NewStore(pool).Query(ctx, historysdk.QueryConditions{BreakfixID: opening.BreakfixID, SortBy: "occurred_at", SortOrder: "ASC"})
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != len(before)+1 || events[len(events)-1].EventType != EXITED_BREAKFIX || !reflect.DeepEqual(before, events[:len(before)]) {
				t.Fatalf("CloseBreakfix must append only the exit and preserve resolution reasons: events=%+v", events)
			}
		})
	}
}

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
