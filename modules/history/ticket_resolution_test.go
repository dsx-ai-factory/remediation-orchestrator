// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func ticketResolutionEvents(t *testing.T, mod *Module, ctx context.Context) []*NodeHistory {
	t.Helper()
	_, events, err := mod.Query(ctx, QueryConditions{Hostname: "node-001", SortBy: "id", SortOrder: "ASC"})
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func insertTicketResolutionEvent(t *testing.T, mod *Module, ctx context.Context, kind string, at time.Time, ticket string) {
	t.Helper()
	tags := map[string]string{"machine_id": "machine-a"}
	if ticket != "" {
		tags["ticket"] = ticket
		tags["status"] = "OPEN"
		tags["resolved"] = "false"
	}
	if err := mod.Insert(ctx, &NodeHistory{
		Hostname: "node-001", WorkflowID: "review-workflow", RunID: "review-run",
		CreatedAt: at, OccurredAt: at, EventType: kind, Tags: tags,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestCloseTicketResolution(t *testing.T) {
	mod, err := NewModuleForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("chronology", func(t *testing.T) { testCloseTicketChronology(t, mod) })
	t.Run("parent and current owner", func(t *testing.T) { testCloseTicketPreservesParentAndCurrentOwner(t, mod) })
	t.Run("concurrent retries and tenant isolation", func(t *testing.T) { testCloseTicketConcurrentRetriesAndTenantIsolation(t, mod) })
}

func testCloseTicketChronology(t *testing.T, mod *Module) {
	t.Helper()
	for _, tc := range []struct {
		name         string
		assignment   int
		exit         int
		close        int
		assignmentID int
		wantError    bool
	}{
		{name: "late review", assignment: 2, exit: 1, close: 3, assignmentID: 2},
		{name: "late review at same timestamp", assignment: 1, exit: 1, close: 3, assignmentID: 2},
		{name: "late review cannot be backdated", assignment: 2, exit: 1, close: 1, assignmentID: 2, wantError: true},
		{name: "ordinary review cannot close after exit", assignment: 1, exit: 2, close: 3, assignmentID: 1, wantError: true},
		{name: "ordinary review before exit at same timestamp", assignment: 1, exit: 1, close: 3, assignmentID: 1, wantError: true},
		{name: "ordinary review can close at exit", assignment: 1, exit: 2, close: 2, assignmentID: 1},
		{name: "ordinary review cannot close before opening", assignment: 1, exit: 2, close: 0, assignmentID: 1, wantError: true},
		{name: "open episode", assignment: 1, exit: -1, close: 3, assignmentID: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tenantScopedContext(t.Context(), uuid.New())
			base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
			at := func(minute int) time.Time { return base.Add(time.Duration(minute) * time.Minute) }
			insertTicketResolutionEvent(t, mod, ctx, ENTERED_BREAKFIX, at(0), "")
			if tc.exit >= 0 && (tc.exit < tc.assignment || (tc.exit == tc.assignment && tc.assignmentID == 2)) {
				insertTicketResolutionEvent(t, mod, ctx, EXITED_BREAKFIX, at(tc.exit), "")
			}
			insertTicketResolutionEvent(t, mod, ctx, ASSIGNED_TO_ENGINEER, at(tc.assignment), "OPS-101")
			if tc.exit > tc.assignment || (tc.exit == tc.assignment && tc.assignmentID == 1) {
				insertTicketResolutionEvent(t, mod, ctx, EXITED_BREAKFIX, at(tc.exit), "")
			}
			before := ticketResolutionEvents(t, mod, ctx)
			opening := before[tc.assignmentID]
			closeErr := mod.CloseTicket(ctx, opening.ID, at(tc.close), "Review resolved")
			if (closeErr != nil) != tc.wantError {
				t.Fatalf("CloseTicket() = %v, want error %v", closeErr, tc.wantError)
			}
			after := ticketResolutionEvents(t, mod, ctx)
			wantCount := len(before)
			if !tc.wantError {
				wantCount++
			}
			if len(after) != wantCount || !reflect.DeepEqual(before, after[:len(before)]) {
				t.Fatalf("original history changed: before=%+v, after=%+v", before, after)
			}
			if tc.wantError {
				return
			}
			closed := after[len(after)-1]
			if closed.BreakfixID != opening.BreakfixID || closed.WorkflowID != opening.WorkflowID || closed.RunID != opening.RunID ||
				closed.EventType != opening.EventType || !closed.OccurredAt.Equal(at(tc.close)) || !closed.CreatedAt.After(at(tc.close)) ||
				closed.Tags["status"] != "CLOSED" || closed.Tags["resolved"] != "true" || closed.Tags["reason"] != "Review resolved" ||
				closed.Tags["machine_id"] != "machine-a" {
				t.Fatalf("invalid resolution receipt: %+v", closed)
			}
			if err := mod.CloseTicket(ctx, opening.ID, at(tc.close+1), "Retry after uncertain response"); err != nil {
				t.Fatal(err)
			}
			if retried := ticketResolutionEvents(t, mod, ctx); !reflect.DeepEqual(after, retried) {
				t.Fatal("retry appended another resolution or changed history")
			}
			if issues := mod.checkExitedBreakfixWithOpenTicket(ticketResolutionEvents(t, mod, ctx)); len(issues) != 0 {
				t.Fatalf("resolved review still fails integrity: %+v", issues)
			}
		})
	}
}

func testCloseTicketPreservesParentAndCurrentOwner(t *testing.T, mod *Module) {
	t.Helper()
	for _, tc := range []struct {
		name          string
		oldTicket     string
		currentTicket string
		currentEvent  string
	}{
		{name: "different tickets", oldTicket: "OPS-101", currentTicket: "OPS-202", currentEvent: ASSIGNED_TO_PROVIDER},
		{name: "reused ticket", oldTicket: "OPS-101", currentTicket: "OPS-101", currentEvent: ASSIGNED_TO_PROVIDER},
		{name: "reused placeholder", oldTicket: "n/a", currentTicket: "n/a", currentEvent: ASSIGNED_TO_PROVIDER},
		{name: "quarantined episode", oldTicket: "OPS-101", currentEvent: QUARANTINE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tenantScopedContext(t.Context(), uuid.New())
			base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
			insertTicketResolutionEvent(t, mod, ctx, ENTERED_BREAKFIX, base, "")
			insertTicketResolutionEvent(t, mod, ctx, EXITED_BREAKFIX, base.Add(time.Minute), "")
			insertTicketResolutionEvent(t, mod, ctx, ASSIGNED_TO_ENGINEER, base.Add(2*time.Minute), tc.oldTicket)
			opening := ticketResolutionEvents(t, mod, ctx)[2]
			insertTicketResolutionEvent(t, mod, ctx, ENTERED_BREAKFIX, base.Add(3*time.Minute), "")
			insertTicketResolutionEvent(t, mod, ctx, tc.currentEvent, base.Add(4*time.Minute), tc.currentTicket)
			before := ticketResolutionEvents(t, mod, ctx)
			currentOwner := before[4]
			if currentOwner.BreakfixID == opening.BreakfixID {
				t.Fatal("fixture did not create independent episodes")
			}
			if closeErr := mod.CloseTicket(ctx, opening.ID, base.Add(5*time.Minute), "Old review resolved"); closeErr != nil {
				t.Fatal(closeErr)
			}
			after := ticketResolutionEvents(t, mod, ctx)
			if len(after) != len(before)+1 || !reflect.DeepEqual(before, after[:len(before)]) {
				t.Fatal("existing history was changed")
			}
			if resolved := after[len(after)-1]; resolved.BreakfixID != opening.BreakfixID {
				t.Fatalf("old review was attached to the current episode: %+v", resolved)
			}
			if owner := CurrentOwnershipEvent(after); owner == nil || owner.ID != currentOwner.ID {
				t.Fatalf("current owner changed: %+v", owner)
			}
			current, err := mod.CurrentBreakfixEvents(ctx, "node-001")
			if err != nil {
				t.Fatal(err)
			}
			if len(current) != 2 || current[1].ID != currentOwner.ID {
				t.Fatalf("resolution leaked into the new episode: %+v", current)
			}
		})
	}
}

func testCloseTicketConcurrentRetriesAndTenantIsolation(t *testing.T, mod *Module) {
	t.Helper()
	ctx := tenantScopedContext(t.Context(), uuid.New())
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	insertTicketResolutionEvent(t, mod, ctx, ENTERED_BREAKFIX, base, "")
	insertTicketResolutionEvent(t, mod, ctx, EXITED_BREAKFIX, base.Add(time.Minute), "")
	insertTicketResolutionEvent(t, mod, ctx, ASSIGNED_TO_ENGINEER, base.Add(2*time.Minute), "OPS-101")
	before := ticketResolutionEvents(t, mod, ctx)
	opening := before[2]
	otherTenant := tenantScopedContext(t.Context(), uuid.New())
	if err := mod.CloseTicket(otherTenant, opening.ID, base.Add(3*time.Minute), "Wrong tenant"); err == nil {
		t.Fatal("cross-tenant resolution succeeded")
	}
	start := make(chan struct{})
	errors := make(chan error, 8)
	var wg sync.WaitGroup
	for range cap(errors) {
		wg.Go(func() {
			<-start
			errors <- mod.CloseTicket(ctx, opening.ID, base.Add(3*time.Minute), "Review resolved")
		})
	}
	close(start)
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	after := ticketResolutionEvents(t, mod, ctx)
	if len(after) != len(before)+1 || !reflect.DeepEqual(before, after[:len(before)]) {
		t.Fatal("concurrent retries duplicated the resolution or changed original history")
	}
	if events := ticketResolutionEvents(t, mod, otherTenant); len(events) != 0 {
		t.Fatalf("resolution escaped tenant scope: %+v", events)
	}
}
