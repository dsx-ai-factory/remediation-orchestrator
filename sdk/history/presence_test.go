// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestNodePresenceDeparted(t *testing.T) {
	seen := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	unseen := seen.Add(3 * 24 * time.Hour)

	tests := []struct {
		name         string
		presence     NodePresence
		wantDeparted bool
		wantAt       time.Time
	}{
		{
			name:         "last event is a departure",
			presence:     NodePresence{LastSeen: &seen, LastUnseen: &unseen},
			wantDeparted: true,
			wantAt:       unseen,
		},
		{
			name:     "came back after leaving",
			presence: NodePresence{LastSeen: &unseen, LastUnseen: &seen},
		},
		{
			name:     "never left",
			presence: NodePresence{LastSeen: &seen},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotAt, gotDeparted := tt.presence.Departed()
			if gotDeparted != tt.wantDeparted {
				t.Fatalf("departed = %v, want %v", gotDeparted, tt.wantDeparted)
			}
			if tt.wantDeparted && !gotAt.Equal(tt.wantAt) {
				t.Errorf("departed at = %v, want %v", gotAt, tt.wantAt)
			}
		})
	}
}

func TestPresenceAggregatesAndTenantIsolation(t *testing.T) {
	store := NewStore(dbtest.NewMaestroTestDB(t))
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	other := tenantcontext.WithTenantUUIDInContext(t.Context(), "22222222-2222-2222-2222-222222222222")
	first := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	left, returned := first.Add(time.Hour), first.Add(2*time.Hour)
	for _, record := range []*Record{
		{Hostname: "node-a", EventType: SEEN, OccurredAt: first},
		{Hostname: "node-a", EventType: UNSEEN, OccurredAt: left},
		{Hostname: "node-a", EventType: SEEN, OccurredAt: returned},
		{Hostname: "node-b", EventType: UNSEEN, OccurredAt: left},
		{Hostname: "node-c", EventType: SEEN, OccurredAt: first},
		{Hostname: "node-c", EventType: UNSEEN, OccurredAt: first},
	} {
		if _, err := store.Append(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Append(other, &Record{Hostname: "node-a", EventType: SEEN, OccurredAt: first.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	got, err := store.NodePresences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []NodePresence{
		{Hostname: "node-a", FirstSeen: &first, LastSeen: &returned, LastUnseen: &left},
		{Hostname: "node-b", LastUnseen: &left},
		{Hostname: "node-c", FirstSeen: &first, LastSeen: &first, LastUnseen: &first},
	}
	if len(got) != len(want) {
		t.Fatalf("presences=%+v, want %+v", got, want)
	}
	for i, presence := range got {
		if presence.Hostname != want[i].Hostname {
			t.Fatalf("hostname=%s, want %s", presence.Hostname, want[i].Hostname)
		}
		for _, pair := range [][2]*time.Time{
			{presence.FirstSeen, want[i].FirstSeen}, {presence.LastSeen, want[i].LastSeen}, {presence.LastUnseen, want[i].LastUnseen},
		} {
			if pair[0] == nil || pair[1] == nil {
				if pair[0] != pair[1] {
					t.Fatalf("presence=%+v, want %+v", presence, want[i])
				}
			} else if !pair[0].Equal(*pair[1]) {
				t.Fatalf("presence=%+v, want %+v", presence, want[i])
			}
		}
	}
	for _, tt := range []struct {
		ctx  context.Context
		want []string
	}{
		{ctx, []string{"node-a", "node-c"}}, {other, []string{"node-a"}},
	} {
		got, err := store.KnownHosts(tt.ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Fatalf("known=%v, want %v", got, tt.want)
		}
	}
}

func TestPresenceSnapshots(t *testing.T) {
	store := NewStore(dbtest.NewMaestroTestDB(t))
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), "11111111-1111-1111-1111-111111111111")
	other := tenantcontext.WithTenantUUIDInContext(t.Context(), "22222222-2222-2222-2222-222222222222")
	if _, _, err := store.RecordSeenNodes(other, "other", "other-run", "", []string{"other-node"}); err != nil {
		t.Fatal(err)
	}
	for i, tt := range []struct {
		hosts        []string
		seen, unseen int
	}{
		{[]string{"node-a", "node-b"}, 2, 0},
		{[]string{"node-a", "node-b"}, 0, 0},
		{[]string{"node-b", "node-c"}, 1, 1},
		{[]string{"node-a", "node-b", "node-c"}, 1, 0},
		{nil, 0, 3},
		{nil, 0, 0},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			workflowID := fmt.Sprintf("snapshot-%d", i)
			seen, unseen, err := store.RecordSeenNodes(ctx, workflowID, "snapshot-run", "", tt.hosts)
			if err != nil {
				t.Fatal(err)
			}
			if seen != tt.seen || unseen != tt.unseen {
				t.Fatalf("seen=%d unseen=%d, want %d/%d", seen, unseen, tt.seen, tt.unseen)
			}
			known, err := store.KnownHosts(ctx, "")
			if err != nil {
				t.Fatal(err)
			}
			if len(known) != len(tt.hosts) {
				t.Fatalf("known=%v, want %v", known, tt.hosts)
			}
			for j := range known {
				if known[j] != tt.hosts[j] {
					t.Fatalf("known=%v, want %v", known, tt.hosts)
				}
			}
			_, records, err := store.Query(ctx, QueryConditions{})
			if err != nil {
				t.Fatal(err)
			}
			var snapshotRecords []*Record
			for _, record := range records {
				if record.WorkflowID == workflowID {
					snapshotRecords = append(snapshotRecords, record)
				}
			}
			if len(snapshotRecords) != tt.seen+tt.unseen {
				t.Fatalf("workflow %s records=%d, want %d", workflowID, len(snapshotRecords), tt.seen+tt.unseen)
			}
			for _, record := range snapshotRecords {
				if record.RunID != "snapshot-run" || record.BreakfixID != 0 {
					t.Fatalf("invalid presence provenance: %+v", record)
				}
			}
		})
	}
	known, err := store.KnownHosts(other, "")
	if err != nil || !reflect.DeepEqual(known, []string{"other-node"}) {
		t.Fatalf("other tenant known=%v error=%v", known, err)
	}
}

func TestPresenceWriteRollbackAndMetrics(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()
	if _, _, err := NewStore(pool).RecordSeenNodes(ctx, "initial", "run", "", []string{"node-a"}); err != nil {
		t.Fatal(err)
	}
	// Fail the second write so the first write must roll back too.
	if _, err := pool.Exec(ctx, "ALTER TABLE node_history ADD CONSTRAINT reject_presence_departure CHECK (event_type <> 'UNSEEN') NOT VALID"); err != nil {
		t.Fatal(err)
	}
	reader := newHistoryMetricReader(t)
	store := NewStore(pool)
	seen, unseen, err := store.RecordSeenNodes(ctx, "failed", "run", "", []string{"node-b"})
	if err == nil || seen != 0 || unseen != 0 {
		t.Fatalf("seen=%d unseen=%d error=%v, want failed snapshot", seen, unseen, err)
	}
	data := collectHistoryMetric(t, reader)
	if len(data.DataPoints) != 2 {
		t.Fatalf("metric series=%d, want SEEN and UNSEEN", len(data.DataPoints))
	}
	for _, point := range data.DataPoints {
		eventType, _ := point.Attributes.Value("event_type")
		if point.Value != 1 || (eventType.AsString() != SEEN && eventType.AsString() != UNSEEN) {
			t.Fatalf("write attempt metric=%+v, want one SEEN and one UNSEEN", point)
		}
	}
	count, records, err := store.Query(ctx, QueryConditions{})
	if err != nil || count != 1 || records[0].Hostname != "node-a" {
		t.Fatalf("partial snapshot persisted: count=%d records=%v error=%v", count, records, err)
	}
}

func TestPresenceCallerTransaction(t *testing.T) {
	pool := dbtest.NewMaestroTestDB(t)
	ctx := t.Context()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	store := NewStore(tx)
	if _, _, err := store.RecordSeenNodes(ctx, "transaction", "run", "", []string{"node-a"}); err != nil {
		t.Fatal(err)
	}
	if known, err := store.KnownHosts(ctx, ""); err != nil || len(known) != 1 {
		t.Fatalf("transaction known=%v error=%v", known, err)
	}
	seen, unseen, snapshotErr := store.RecordSeenNodes(ctx, "transaction", "run", "", nil)
	if snapshotErr != nil || seen != 0 || unseen != 1 {
		t.Fatalf("empty snapshot seen=%d unseen=%d error=%v", seen, unseen, snapshotErr)
	}
	if known, err := store.KnownHosts(ctx, ""); err != nil || len(known) != 0 {
		t.Fatalf("empty snapshot left present hosts: known=%v error=%v", known, err)
	}
	presences, presenceErr := store.NodePresences(ctx)
	if presenceErr != nil || len(presences) != 1 {
		t.Fatalf("transaction presences=%v error=%v", presences, presenceErr)
	}
	if _, departed := presences[0].Departed(); !departed {
		t.Fatalf("later snapshot did not mark host departed: %+v", presences[0])
	}
	if count, err := NewStore(pool).TotalCount(ctx); err != nil || count != 0 {
		t.Fatalf("uncommitted presence visible: count=%d error=%v", count, err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if count, err := NewStore(pool).TotalCount(ctx); err != nil || count != 0 {
		t.Fatalf("rolled-back presence persisted: count=%d error=%v", count, err)
	}
}
