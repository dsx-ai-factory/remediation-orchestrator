// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package episode

import (
	"context"
	"fmt"
	"strings"
	"time"

	historysdk "github.com/dsx-ai-factory/remediation-orchestrator/sdk/history"
)

// CloseTicket keeps the opening assignment's episode and serializes concurrent receipts.
func (s *Store) CloseTicket(ctx context.Context, id int, occurredAt time.Time, reason string) (err error) {
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	if reason == "" {
		reason = "Ticket closed" // Default reason
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ticket resolution: %w", err)
	}
	defer tx.Rollback(ctx)
	// Lock the opening assignment so overlapping activity attempts cannot append
	// competing resolutions after reading the same unresolved state.
	records, err := s.query(ctx, tx, historysdk.QueryConditions{ID: id}, true)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return fmt.Errorf("record %d not found", id)
	}
	recordToClose := records[0]
	if !IsAssignmentEvent(recordToClose.EventType) {
		return fmt.Errorf("record %d has no ticket to close", id)
	}
	if recordToClose.Tags["ticket"] == "" {
		return fmt.Errorf("record %d has no ticket to close", id)
	}
	// CLOSED status alone still needs an explicit resolved=true receipt.
	if strings.EqualFold(recordToClose.Tags["resolved"], "true") {
		return nil // Already closed
	}
	records, err = s.query(ctx, tx, historysdk.QueryConditions{
		BreakfixID: recordToClose.BreakfixID,
		EventTypes: []string{recordToClose.EventType, EXITED_BREAKFIX},
		SortBy:     "occurred_at",
		SortOrder:  "ASC",
	}, false)
	if err != nil {
		return err
	}
	// A previous attempt may already have committed its resolution after an exit.
	// Check that receipt before rejecting the requested close time against the exit.
	for _, rec := range records {
		if IsAssignmentEvent(rec.EventType) && rec.Tags["ticket"] == recordToClose.Tags["ticket"] &&
			strings.EqualFold(rec.Tags["resolved"], "true") &&
			(rec.OccurredAt.After(recordToClose.OccurredAt) ||
				(rec.OccurredAt.Equal(recordToClose.OccurredAt) && rec.ID > recordToClose.ID)) {
			return nil
		}
	}
	for _, rec := range records {
		if rec.EventType == EXITED_BREAKFIX {
			openedAfterExit := recordToClose.OccurredAt.After(rec.OccurredAt) ||
				(recordToClose.OccurredAt.Equal(rec.OccurredAt) && recordToClose.ID > rec.ID)
			if occurredAt.After(rec.OccurredAt) && !openedAfterExit {
				return fmt.Errorf("ticket can't be closed after %v because that is when the breakfix was closed", rec.OccurredAt)
			}
		} else if rec.Tags["ticket"] == recordToClose.Tags["ticket"] {
			if occurredAt.Before(rec.OccurredAt) {
				return fmt.Errorf("ticket can't be closed before %v because that is when it was opened", rec.OccurredAt)
			}
		}
	}
	closeTicketEvent := *recordToClose
	closeTicketEvent.ID = 0
	closeTicketEvent.CreatedAt = time.Time{}
	closeTicketEvent.Tags["status"] = "CLOSED"
	closeTicketEvent.Tags["resolved"] = "true"
	closeTicketEvent.Tags["reason"] = reason
	closeTicketEvent.OccurredAt = occurredAt

	// Only ticket closure pins the episode; ordinary inserts still derive it.
	var breakfixID *int
	if recordToClose.BreakfixID > 0 {
		breakfixID = &recordToClose.BreakfixID
	}
	if err := s.insert(ctx, tx, &closeTicketEvent, breakfixID); err != nil {
		return fmt.Errorf("append ticket resolution: %w", err)
	}
	return tx.Commit(ctx)
}

// CloseBreakfix closes outstanding tickets and records the episode's exit.
func (s *Store) CloseBreakfix(ctx context.Context, breakfixID int, occurredAt time.Time) (err error) {
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	_, exitingEvents, err := historysdk.NewStore(s.db).Query(ctx, historysdk.QueryConditions{
		BreakfixID: breakfixID,
		SortBy:     "occurred_at",
		SortOrder:  "ASC",
	})
	if err != nil {
		return err
	}
	if len(exitingEvents) == 0 {
		return fmt.Errorf("breakfix %d not found", breakfixID)
	}
	latestEventTime := exitingEvents[len(exitingEvents)-1].OccurredAt
	if occurredAt.Before(latestEventTime) {
		return fmt.Errorf("breakfix can't be closed before %v because it has events happening on that time", latestEventTime)
	}
	// Analyze existing events
	unresolvedTicketEvents := map[string]*historysdk.Record{}
	var enteredEvent *historysdk.Record
	var exitedEvent *historysdk.Record
	for _, ev := range exitingEvents {
		if ev.EventType == ENTERED_BREAKFIX {
			enteredEvent = ev
		}
		if ev.EventType == EXITED_BREAKFIX {
			exitedEvent = ev
		}
		ticket := ev.Tags["ticket"]
		if ticket == "" {
			continue
		}
		if isTicketResolved(ev.Tags) {
			delete(unresolvedTicketEvents, ticket)
		} else {
			unresolvedTicketEvents[ticket] = ev
		}
	}
	if enteredEvent == nil {
		return fmt.Errorf("breakfix can't be closed becuse it doesn't have an ENTERED_BREAKFIX event")
	}
	if exitedEvent != nil && occurredAt.After(exitedEvent.OccurredAt) {
		return fmt.Errorf("breakfix can't be closed after %v because an EXITED_BREAKFIX event already exists at that time", exitedEvent.OccurredAt)
	}
	// Create new events to close tickets
	newEvents := []*historysdk.Record{}
	for _, unresolvedTicketEvent := range unresolvedTicketEvents {
		closeTicketEvent := *unresolvedTicketEvent
		closeTicketEvent.ID = 0
		closeTicketEvent.Tags["status"] = "CLOSED"
		closeTicketEvent.Tags["resolved"] = "true"
		closeTicketEvent.Tags["reason"] = "Breakfix closed"
		closeTicketEvent.OccurredAt = occurredAt
		newEvents = append(newEvents, &closeTicketEvent)
	}
	// Create exit event if needed
	if exitedEvent == nil {
		exitedBreakfixEvent := *enteredEvent
		exitedBreakfixEvent.ID = 0
		exitedBreakfixEvent.EventType = EXITED_BREAKFIX
		exitedBreakfixEvent.Tags["reason"] = "Breakfix closed"
		exitedBreakfixEvent.OccurredAt = occurredAt
		newEvents = append(newEvents, &exitedBreakfixEvent)
	}
	err = s.BatchInsert(ctx, newEvents)
	return err
}
