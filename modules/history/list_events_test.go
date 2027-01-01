// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package history

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestListEventsPaging(t *testing.T) {
	mod, err := NewModuleForTest(t)
	require.NoError(t, err)
	a, b := uuid.New(), uuid.New()
	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), a.String())
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), b.String())
	start := time.Date(2026, 1, 1, 0, 0, 0, 123456000, time.UTC)
	insert := func(tenant uuid.UUID, host, kind string, offset time.Duration) int {
		var id int
		insertErr := mod.pool.QueryRow(t.Context(), `INSERT INTO node_history
   (tenant_uuid, hostname, breakfix_id, event_type, occurred_at, workflow_id, run_id, tags)
   VALUES (@tenant, @host, 42, @kind, @occurred, 'workflow', 'run', '{}') RETURNING id`,
			pgx.NamedArgs{"tenant": tenant, "host": host, "kind": kind, "occurred": start.Add(offset)}).Scan(&id)
		require.NoError(t, insertErr)
		return id
	}
	last := insert(a, "one", EXITED_BREAKFIX, time.Microsecond)
	first := insert(a, "one", ENTERED_BREAKFIX, 0)
	foreign := insert(b, "one", ENTERED_BREAKFIX, 0)
	fallback := insert(tenant.DefaultTenantUUID, "one", ENTERED_BREAKFIX, 0)
	second := insert(a, "two", ENTERED_BREAKFIX, 0)
	insert(a, "one", DIAGNOSED, 0)
	insert(a, "one", ENTERED_BREAKFIX, -time.Microsecond)
	insert(a, "one", EXITED_BREAKFIX, 2*time.Microsecond)
	args := listEventsArgs{FromTime: start.Format(time.RFC3339Nano), ToTime: start.Add(time.Microsecond + time.Nanosecond).Format(time.RFC3339Nano), PageSize: 1, EventTypes: []string{EXITED_BREAKFIX, ENTERED_BREAKFIX}}
	read := func(ctx context.Context, args listEventsArgs, ids ...int) string {
		page, readErr := mod.activityListEvents(ctx, args)
		require.NoError(t, readErr)
		require.Len(t, page.Events, len(ids))
		for i, id := range ids {
			require.Equal(t, id, page.Events[i].ID)
		}
		return page.NextPageToken
	}
	require.Empty(t, read(ctxB, args, foreign))
	require.Empty(t, read(t.Context(), args, fallback))
	args.PageToken = read(ctxA, args, first)
	require.NotEmpty(t, args.PageToken)
	args.PageSize = 2
	args.EventTypes = []string{ENTERED_BREAKFIX, EXITED_BREAKFIX, ENTERED_BREAKFIX}
	require.Empty(t, read(ctxA, args, second, last))
	require.Empty(t, read(tenantScopedContext(ctxB, a), args, second, last))
	for _, ctx := range []context.Context{ctxB, t.Context()} {
		_, err = mod.activityListEvents(ctx, args)
		require.ErrorContains(t, err, "page_token")
	}
	args.Hostname = "one"
	_, err = mod.activityListEvents(ctxA, args)
	require.ErrorContains(t, err, "page_token")
	args.PageToken = "!"
	_, err = mod.activityListEvents(ctxA, args)
	require.ErrorContains(t, err, "page_token")
	args.PageToken = ""
	require.Empty(t, read(ctxA, args, first, last))
}

func TestListEventsValidation(t *testing.T) {
	id := int64(42)
	zero := int64(0)
	const ts = "2026-01-01T00:00:00Z"
	_, precisionErr := (listEventsArgs{PageSize: 1, FromTime: ts, ToTime: "2026-01-01T00:00:00.0000000001Z"}).conditions()
	require.ErrorContains(t, precisionErr, "nine fractional digits")
	for _, args := range []listEventsArgs{
		{PageSize: 1},
		{BreakfixID: &id},
		{BreakfixID: &id, PageSize: 101},
		{BreakfixID: &zero, PageSize: 1, FromTime: ts, ToTime: "2027-01-01T00:00:00Z"},
		{BreakfixID: &id, PageSize: 1, Hostname: " one"},
		{BreakfixID: &id, PageSize: 1, EventTypes: []string{"invalid"}},
		{BreakfixID: &id, PageSize: 1, FromTime: ts},
		{PageSize: 1, FromTime: ts, ToTime: ts},
		{PageSize: 1, FromTime: "invalid", ToTime: ts},
		{PageSize: 1, FromTime: ts, ToTime: "2025-01-01T00:00:00Z"},
	} {
		_, err := args.conditions()
		require.Error(t, err, "%+v", args)
	}
}

func TestListEventsStarlark(t *testing.T) {
	mod, err := NewModuleForTest(t)
	require.NoError(t, err)
	for _, kind := range []string{ENTERED_BREAKFIX, EXITED_BREAKFIX} {
		require.NoError(t, mod.Insert(t.Context(), &NodeHistory{Hostname: "node", EventType: kind, Tags: map[string]string{"reason": "test"}}))
	}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("history", mod)))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "events.star", Contents: `
def main():
    invalid = history.list_events(breakfix_id = 42, event_types = [None], maestro = {"use_result": True})
    if not invalid.is_err() or "event_types[0]" not in invalid.error:
        fail("expected a normal event type argument error")
    invalid = history.list_events(breakfix_id = 42, page_size = 100.5, maestro = {"use_result": True})
    if not invalid.is_err() or "page_size" not in invalid.error:
        fail("fractional page size must fail")
    events, token = history.list_events(from_time = "2000-01-01T00:00:00Z", to_time = "2100-01-01T00:00:00Z", page_size = 1)
    if len(events) != 1 or not token or events[0].tags["reason"] != "test":
        fail("missing first event or cursor")
    events, token = history.list_events(breakfix_id = None, from_time = "2000-01-01T00:00:00Z", to_time = "2100-01-01T00:00:00Z", page_token = token)
    if len(events) != 1 or token or events[0].event_type != history.EXITED_BREAKFIX:
        fail("missing closed event")
    events, token = history.list_events(breakfix_id = events[0].breakfix_id, event_types = [history.ENTERED_BREAKFIX])
    if len(events) != 1 or token or events[0].hostname != "node":
        fail("missing closed record")
    events, token = history.list_events(breakfix_id = events[0].breakfix_id + 1)
    if events != [] or token != "":
        fail("expected empty page")
`})
	require.NoError(t, err)
	main, err := session.GetGlobal("main")
	require.NoError(t, err)
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(mod.activityListEvents, activity.RegisterOptions{Name: "history/list_events"})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return err
	})
	require.NoError(t, env.GetWorkflowError())
}

func TestListEventsByteLimit(t *testing.T) {
	mod, err := NewModuleForTest(t)
	require.NoError(t, err)
	for _, size := range []int{maxEventPageBytes / 2, maxEventPageBytes / 2, maxEventPageBytes} {
		require.NoError(t, mod.Insert(t.Context(), &NodeHistory{Hostname: "node", EventType: DIAGNOSED, Tags: map[string]string{"detail": strings.Repeat("x", size)}}))
	}
	args := listEventsArgs{PageSize: 100, FromTime: "2000-01-01T00:00:00Z", ToTime: "2100-01-01T00:00:00Z"}
	for range 2 {
		page, readErr := mod.activityListEvents(t.Context(), args)
		require.NoError(t, readErr)
		require.Len(t, page.Events, 1)
		require.Len(t, page.Events[0].Tags["detail"], maxEventPageBytes/2)
		require.NotEmpty(t, page.NextPageToken)
		args.PageToken = page.NextPageToken
	}
	_, err = mod.activityListEvents(t.Context(), args)
	require.ErrorContains(t, err, "event_too_large")
}
