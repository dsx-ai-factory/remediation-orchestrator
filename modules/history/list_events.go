// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	maxEventPageSize = 100
	// Leave room for the activity response envelope and token.
	maxEventPageBytes = (1 << 20) - 1024
)

type listEventsArgs struct {
	Hostname         string
	BreakfixID       *int64
	EventTypes       []string
	FromTime, ToTime string
	PageSize         int
	PageToken        string
}

type eventPage struct {
	Events        []*NodeHistory
	NextPageToken string
}

type eventCursor struct {
	OccurredAt time.Time
	ID         int
	Scope      string
}

func (mod *Module) listEvents(ctx workflow.Context, hostname string, breakfixID, eventTypes starlark.Value, fromTime, toTime string, pageSize starlark.Value, pageToken string) ([]*NodeHistory, string, error) {
	size, err := starlark.AsInt32(pageSize)
	if err != nil {
		return nil, "", fmt.Errorf("page_size must be an integer")
	}
	args := listEventsArgs{Hostname: hostname, FromTime: fromTime, ToTime: toTime, PageSize: size, PageToken: pageToken}
	types, ok := eventTypes.(*starlark.List)
	if !ok {
		return nil, "", fmt.Errorf("event_types must be a list of strings")
	}
	for i := range types.Len() {
		kind, valid := starlark.AsString(types.Index(i))
		if !valid {
			return nil, "", fmt.Errorf("event_types[%d] must be a string", i)
		}
		args.EventTypes = append(args.EventTypes, kind)
	}
	if breakfixID != starlark.None {
		var id int64
		if idErr := starlark.AsInt(breakfixID, &id); idErr != nil {
			return nil, "", fmt.Errorf("breakfix_id must be a positive integer or None")
		}
		args.BreakfixID = &id
	}
	page, err := mod.fn.listEvents(ctx, args).Get(ctx)
	if err != nil {
		return nil, "", err
	}
	return page.Events, page.NextPageToken, nil
}

func (mod *Module) activityListEvents(ctx context.Context, args listEventsArgs) (*eventPage, error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	filter, err := args.conditions()
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "invalid_history_filter", nil)
	}
	selectClause, where, order, limit, params := filter.prepareSQL(tenantUUID)
	// Detect accidental token reuse. The SQL predicate enforces tenant isolation on every read.
	key := fmt.Sprintf("%s %q %d %q %s %s", tenantUUID, filter.Hostname,
		filter.BreakfixID, filter.EventTypes, filter.FromTime, filter.ToTime)
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	if args.PageToken != "" {
		var cursor eventCursor
		data, decodeErr := base64.RawURLEncoding.DecodeString(args.PageToken)
		if decodeErr != nil || json.Unmarshal(data, &cursor) != nil || cursor.Scope != scope || cursor.ID <= 0 || cursor.OccurredAt.IsZero() {
			return nil, temporal.NewNonRetryableApplicationError("invalid page_token for this history query", "invalid_page_token", nil)
		}
		where += " AND (occurred_at, id) > (@after_time, @after_id)"
		params["after_time"] = cursor.OccurredAt
		params["after_id"] = cursor.ID
	}
	rows, err := mod.pool.Query(ctx, selectClause+" FROM node_history"+where+order+limit, params)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return readEventPage(rows, args.PageSize, scope)
}

func readEventPage(rows pgx.Rows, pageSize int, scope string) (*eventPage, error) {
	page := &eventPage{Events: make([]*NodeHistory, 0, pageSize)}
	remaining := maxEventPageBytes
	for rows.Next() {
		event, err := pgx.RowToAddrOfStructByName[NodeHistory](rows)
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(event)
		if err != nil {
			return nil, err
		}
		remaining -= len(encoded) + 1
		if len(page.Events) == pageSize || remaining < 0 {
			if len(page.Events) == 0 {
				return nil, temporal.NewNonRetryableApplicationError("history event exceeds the page byte limit", "event_too_large", nil)
			}
			last := page.Events[len(page.Events)-1]
			token, err := json.Marshal(eventCursor{OccurredAt: last.OccurredAt.UTC(), ID: last.ID, Scope: scope})
			if err != nil {
				return nil, err
			}
			page.NextPageToken = base64.RawURLEncoding.EncodeToString(token)
			break
		}
		page.Events = append(page.Events, event)
	}
	return page, rows.Err()
}

func (args listEventsArgs) conditions() (QueryConditions, error) {
	f := QueryConditions{Hostname: args.Hostname, SortBy: "occurred_at", SortOrder: "asc"}
	if len(args.PageToken) > 512 {
		return f, fmt.Errorf("page_token is too long")
	}
	if args.PageSize < 1 || args.PageSize > maxEventPageSize {
		return f, fmt.Errorf("page_size must be between 1 and %d", maxEventPageSize)
	}
	f.Limit = args.PageSize + 1
	if strings.TrimSpace(args.Hostname) != args.Hostname {
		return f, fmt.Errorf("hostname must not contain surrounding whitespace")
	}
	if args.BreakfixID != nil {
		if *args.BreakfixID <= 0 {
			return f, fmt.Errorf("breakfix_id must be positive")
		}
		f.BreakfixID = int(*args.BreakfixID)
	}
	if err := ValidateEventTypes(args.EventTypes); err != nil {
		return f, err
	}
	f.EventTypes = slices.Clone(args.EventTypes)
	slices.Sort(f.EventTypes)
	f.EventTypes = slices.Compact(f.EventTypes)
	if args.FromTime == "" && args.ToTime == "" && f.BreakfixID > 0 {
		return f, nil
	}
	if args.FromTime == "" || args.ToTime == "" {
		return f, fmt.Errorf("supply both from_time and to_time or a breakfix_id without time bounds")
	}
	from, err := parseEventTime(args.FromTime)
	if err != nil {
		return f, fmt.Errorf("invalid from_time: %w", err)
	}
	to, err := parseEventTime(args.ToTime)
	if err != nil {
		return f, fmt.Errorf("invalid to_time: %w", err)
	}
	if !from.Before(to) {
		return f, fmt.Errorf("from_time must precede to_time")
	}
	f.FromTime = eventTimeBound(from)
	f.ToTime = eventTimeBound(to)
	return f, nil
}

func parseEventTime(value string) (time.Time, error) {
	// time.Parse silently truncates fractional digits beyond nanoseconds.
	if _, fraction, ok := strings.Cut(value, "."); ok && strings.IndexAny(fraction, "Z+-") > 9 {
		return time.Time{}, fmt.Errorf("expected at most nine fractional digits")
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil || strings.Contains(value, ",") || eventTimeBound(t).IsZero() {
		return time.Time{}, fmt.Errorf("expected a nonzero RFC3339 timestamp")
	}
	return t, nil
}

// Round both half-open bounds up to the first representable PostgreSQL timestamp.
func eventTimeBound(t time.Time) time.Time {
	return t.UTC().Add(time.Microsecond - time.Nanosecond).Truncate(time.Microsecond)
}
