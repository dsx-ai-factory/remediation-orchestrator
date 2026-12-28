// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestAppendPreservesExplicitEpisodeAssociation(t *testing.T) {
	store := NewStore(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()
	for _, tt := range []struct {
		eventType string
		episode   int
	}{
		{SEEN, 0},
		{"ENTERED_BREAKFIX", 0},
		{"REPAIR", 123},
		{UNSEEN, 0},
	} {
		input := &Record{Hostname: "node-001", EventType: tt.eventType, BreakfixID: tt.episode}
		stored, err := store.Append(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		if stored.ID == 0 || stored.CreatedAt.IsZero() || stored.OccurredAt.IsZero() || stored.Tags == nil || stored.BreakfixID != tt.episode {
			t.Fatalf("unexpected stored metadata or episode: %+v", stored)
		}
		if input.ID != 0 || !input.CreatedAt.IsZero() || !input.OccurredAt.IsZero() || input.Tags != nil {
			t.Fatalf("Append modified its input: %+v", input)
		}
	}
	if _, err := store.Append(ctx, nil); err == nil {
		t.Fatal("accepted a nil record")
	}
}

func TestStoreTenantIsolationAndQueries(t *testing.T) {
	store := NewStore(dbtest.NewMaestroTestDB(t))
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	other := tenantcontext.WithTenantUUIDInContext(t.Context(), "22222222-2222-2222-2222-222222222222")
	when := time.Now().UTC().Truncate(time.Microsecond)
	var first *Record
	for _, tenantCtx := range []context.Context{ctx, other} {
		for _, eventType := range []string{SEEN, UNSEEN, SEEN} {
			record, err := store.Append(tenantCtx, &Record{
				Hostname: "node-001", EventType: eventType,
				OccurredAt: when, CreatedAt: when, Tags: map[string]string{"reason": "test"},
			})
			if err != nil {
				t.Fatal(err)
			}
			if first == nil {
				first = record
			}
		}
	}
	count, records, err := store.Query(ctx, QueryConditions{
		Hostname: "node-001", EventTypes: []string{SEEN}, Tags: map[string]string{"reason": "te%"},
		Limit: 1, Offset: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(records) != 1 || records[0].ID <= first.ID || !records[0].OccurredAt.Equal(when) {
		t.Fatalf("count=%d records=%+v, want the second matching event", count, records)
	}
	latest, err := store.LastEventsByType(ctx, []string{"node-001"}, []string{SEEN, UNSEEN})
	if err != nil {
		t.Fatal(err)
	}
	if latest["node-001"][SEEN].ID != records[0].ID {
		t.Fatal("latest-event lookup did not break timestamp ties by ID")
	}
	for _, mutate := range []func() error{
		func() error { return store.SetTagValues(other, first.ID, map[string]string{"reason": "changed"}) },
		func() error { return store.SetOccurredAt(other, first.ID, when.Add(time.Hour)) },
		func() error { return store.Delete(other, first.ID) },
	} {
		if err = mutate(); err != nil {
			t.Fatal(err)
		}
	}
	owned, err := store.Select(ctx, QueryConditions{ID: first.ID})
	if err != nil || len(owned) != 1 || !reflect.DeepEqual(owned[0], first) {
		t.Fatalf("another tenant changed the event: records=%+v error=%v", owned, err)
	}
	if err = store.SetTagValues(ctx, first.ID, map[string]string{"extra": "value"}); err != nil {
		t.Fatal(err)
	}
	keys, err := store.DistinctTagKeys(ctx)
	if err != nil || !reflect.DeepEqual(keys, []string{"extra", "reason"}) {
		t.Fatalf("tag keys=%v error=%v", keys, err)
	}
	if err := store.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if count, err := store.TotalCount(ctx); err != nil || count != 2 {
		t.Fatalf("count=%d error=%v after deleting one tenant event", count, err)
	}
}

func TestStoreTransactionRollback(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	store := NewStore(tx)
	stored, err := store.Append(ctx, &Record{Hostname: "node-001", EventType: SEEN})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SelectForUpdate(ctx, QueryConditions{ID: stored.ID}); err != nil {
		t.Fatal(err)
	}
	if count, records, err := store.Query(ctx, QueryConditions{}); err != nil || count != 1 || len(records) != 1 {
		t.Fatalf("transaction read: count=%d records=%v error=%v", count, records, err)
	}
	if count, err := NewStore(pool).TotalCount(ctx); err != nil || count != 0 {
		t.Fatalf("uncommitted event escaped: count=%d error=%v", count, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := NewStore(pool).TotalCount(ctx); err != nil || count != 0 {
		t.Fatalf("rolled-back event escaped: count=%d error=%v", count, err)
	}
	if _, err := NewStore(pool).SelectForUpdate(ctx, QueryConditions{}); err == nil {
		t.Fatal("accepted a locking read outside a transaction")
	}
}

func TestInvalidQueryFilters(t *testing.T) {
	store := &Store{}
	for _, filter := range []QueryConditions{
		{Limit: -1},
		{Offset: -1},
		{SortBy: "hostname; DROP TABLE node_history"},
		{SortOrder: "sideways"},
		{Tags: map[string]string{"invalid-key": "value"}},
		{FromTime: time.Now().Add(time.Hour), ToTime: time.Now()},
	} {
		if _, _, err := store.Query(t.Context(), filter); err == nil {
			t.Fatalf("accepted invalid query before database access: %+v", filter)
		}
	}
}

func TestStoreQueryUnicodeTagKeys(t *testing.T) {
	store := NewStore(dbtest.NewMaestroTestDB(t))
	ctx := t.Context()
	tags := map[string]string{"reason": "fault", "état": "open", "状態": "drain", "rack٢": "r1"}
	record, err := store.Append(ctx, &Record{Hostname: "node-001", EventType: SEEN, Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		tags  map[string]string
		count int
	}{
		{"ASCII", map[string]string{"reason": "FAU%"}, 1},
		{"accented letters", map[string]string{"état": "OPEN"}, 1},
		{"non-Latin letters", map[string]string{"状態": "drain"}, 1},
		{"Unicode digits", map[string]string{"rack٢": "r1"}, 1},
		{"multiple keys", tags, 1},
		{"mismatched value", map[string]string{"état": "open", "状態": "idle"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			count, records, err := store.Query(ctx, QueryConditions{Tags: tt.tags})
			if err != nil {
				t.Fatal(err)
			}
			if count != tt.count || len(records) != tt.count {
				t.Fatalf("count=%d records=%v, want %d matches", count, records, tt.count)
			}
			if len(records) != 0 && records[0].ID != record.ID {
				t.Fatalf("matched event %d, want %d", records[0].ID, record.ID)
			}
		})
	}
}
