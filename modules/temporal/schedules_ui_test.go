// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporal

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	sdktemporal "go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type schedulesUIFixture struct {
	t   *testing.T
	ctx context.Context
	tc  client.Client
	tui *temporalUI
}

func newSchedulesUIFixture(t *testing.T) *schedulesUIFixture {
	ti := temporaltest.GetSharedTemporal(t)
	tc := ti.GetClient()
	ctx := temporalutil.WithClient(context.Background(), tc)

	return &schedulesUIFixture{t: t, ctx: ctx, tc: tc, tui: newTemporalUI("http://temporal/")}
}

// createSchedule registers a schedule and returns once the schedule is
// observable (after Temporal does some async indexing).
func (f *schedulesUIFixture) createSchedule(id, workflowName, taskQueue string) {
	f.createScheduleWithSearchAttributes(id, workflowName, taskQueue, sdktemporal.SearchAttributes{})
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, total := f.listSchedulesWithContext(f.ctx, htmlutil.TableRequest{
			Page:     1,
			PageSize: 1,
			Filters:  map[string]string{"schedule_id": id},
		})
		if total >= 1 {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for schedule %s to appear in listing", id)
		}
	}
}

func (f *schedulesUIFixture) createScheduleWithSearchAttributes(id, workflowName, taskQueue string, attrs sdktemporal.SearchAttributes) {
	opts := client.ScheduleOptions{
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: 24 * time.Hour}},
		},
		TypedSearchAttributes: attrs,
		Action: &client.ScheduleWorkflowAction{
			Workflow:  workflowName,
			TaskQueue: taskQueue,
		},
	}
	if err := workflowexec.Global().CreateOrUpdateSchedule(f.ctx, f.tc, workflowexec.GlobalScheduleRequest{
		ID: id, ActionID: id, Options: opts,
	}); err != nil {
		f.t.Fatalf("failed to create schedule %s: %v", id, err)
	}
	f.t.Cleanup(func() {
		_ = f.tc.ScheduleClient().GetHandle(f.ctx, id).Delete(f.ctx)
	})
}

func (f *schedulesUIFixture) listSchedulesWithContext(ctx context.Context, req htmlutil.TableRequest) (rows []map[string]any, total int) {
	provider, err := f.tui.newSchedulesTableProvider(ctx, f.tui.temporalUIBaseURL)
	if err != nil {
		f.t.Fatalf("newSchedulesTableProvider failed: %v", err)
	}
	data, err := provider.GetData(ctx, req)
	if err != nil {
		f.t.Fatalf("GetData failed: %v", err)
	}
	rows = make([]map[string]any, len(data.Rows))
	for i, r := range data.Rows {
		m, ok := r.(map[string]any)
		if !ok {
			f.t.Fatalf("row %d is not map[string]any: %T", i, r)
		}
		rows[i] = m
	}
	return rows, data.TotalItems
}

func (f *schedulesUIFixture) waitForScheduleRows(ctx context.Context, req htmlutil.TableRequest, wantTotal int) []map[string]any {
	deadline := time.Now().Add(10 * time.Second)
	for {
		rows, total := f.listSchedulesWithContext(ctx, req)
		if total == wantTotal {
			return rows
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("timed out waiting for %d schedules; last total = %d", wantTotal, total)
		}
	}
}

// triggerScheduledRunAndWait kicks off a one-off run of the schedule, waits for
// it to complete, and only returns once the execution is observable.
func (f *schedulesUIFixture) triggerScheduledRunAndWait(scheduleID string) {
	start := time.Now()
	if err := f.tc.ScheduleClient().GetHandle(f.ctx, scheduleID).Trigger(f.ctx, client.ScheduleTriggerOptions{}); err != nil {
		f.t.Fatalf("failed to trigger schedule: %v", err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var wfRun client.WorkflowRun
	for {
		resp, err := f.tc.ListWorkflow(f.ctx, &workflowservice.ListWorkflowExecutionsRequest{
			Query: fmt.Sprintf("TemporalScheduledById = '%s'", temporalutil.EscapeVisibilityValue(scheduleID)),
		})
		if err != nil {
			f.t.Fatalf("failed to list workflows: %v", err)
		}
		for _, exec := range resp.Executions {
			if exec.GetStartTime().AsTime().After(start) {
				wfRun = f.tc.GetWorkflow(f.ctx, exec.Execution.GetWorkflowId(), exec.Execution.GetRunId())
				break
			}
		}
		if wfRun != nil {
			break
		}
		if time.Now().After(deadline) {
			f.t.Fatal("timed out waiting for workflow to appear in visibility store")
		}
	}
	if err := wfRun.Get(f.ctx, nil); err != nil {
		f.t.Fatalf("workflow execution failed: %v", err)
	}
}

func TestSchedulesTableProvider_TenantScopedScheduleListing(t *testing.T) {
	f := newSchedulesUIFixture(t)

	tenantA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	tenantB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	ctxA := tenant.NewContext(f.ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantA},
		TenantID:        "tenant-a",
	})
	prefix := "test-schedule-tenant-scoped-" + t.Name() + "-"

	alphaDisplayID := prefix + "alpha"
	bravoDisplayID := prefix + "bravo"
	renamedDisplayID := prefix + "renamed"
	alphaFullID := "tenant-a:" + tenantA.String() + ":" + alphaDisplayID
	bravoFullID := "tenant-a:" + tenantA.String() + ":" + bravoDisplayID
	renamedFullID := "old-tenant-a:" + tenantA.String() + ":" + renamedDisplayID
	legacyTenantAID := "tenant-a:" + prefix + "legacy"
	tenantBFullID := "tenant-b:" + tenantB.String() + ":" + prefix + "tenant-b"
	tenantAAttrs := sdktemporal.NewSearchAttributes(
		sdktemporal.NewSearchAttributeKeyKeyword(core.SearchAttributeTenantUUID).ValueSet(tenantA.String()),
	)
	tenantBAttrs := sdktemporal.NewSearchAttributes(
		sdktemporal.NewSearchAttributeKeyKeyword(core.SearchAttributeTenantUUID).ValueSet(tenantB.String()),
	)

	f.createScheduleWithSearchAttributes(bravoFullID, "test-noop-workflow", "test-schedules-ui-tenant-a", tenantAAttrs)
	f.createScheduleWithSearchAttributes(alphaFullID, "test-noop-workflow", "test-schedules-ui-tenant-a", tenantAAttrs)
	f.createScheduleWithSearchAttributes(renamedFullID, "test-noop-workflow", "test-schedules-ui-renamed-tenant-a", tenantAAttrs)
	f.createScheduleWithSearchAttributes(tenantBFullID, "test-noop-workflow", "test-schedules-ui-tenant-b", tenantBAttrs)
	f.createScheduleWithSearchAttributes(legacyTenantAID, "test-noop-workflow", "test-schedules-ui-legacy", sdktemporal.SearchAttributes{})

	rows := f.waitForScheduleRows(ctxA, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "schedule_id",
		SortDir:    htmlutil.SortAsc,
		Filters:    map[string]string{"schedule_id": prefix},
	}, 3)
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3", len(rows))
	}
	if got := rows[0]["schedule_id"]; got != alphaDisplayID {
		t.Errorf("first schedule_id = %v, want %s", got, alphaDisplayID)
	}
	if got := rows[1]["schedule_id"]; got != bravoDisplayID {
		t.Errorf("second schedule_id = %v, want %s", got, bravoDisplayID)
	}
	if got := rows[2]["schedule_id"]; got != renamedDisplayID {
		t.Errorf("third schedule_id = %v, want %s", got, renamedDisplayID)
	}
	if got := rows[0]["temporal_url"]; got != "http://temporal/schedules/"+url.PathEscape(alphaFullID) {
		t.Errorf("temporal_url = %v, want full schedule ID URL", got)
	}
	if got := rows[2]["temporal_url"]; got != "http://temporal/schedules/"+url.PathEscape(renamedFullID) {
		t.Errorf("renamed temporal_url = %v, want full schedule ID URL", got)
	}

	rows = f.waitForScheduleRows(ctxA, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "schedule_id",
		SortDir:    htmlutil.SortAsc,
		Filters:    map[string]string{"schedule_id": "alpha"},
	}, 1)
	if got := rows[0]["schedule_id"]; got != alphaDisplayID {
		t.Errorf("filtered schedule_id = %v, want %s", got, alphaDisplayID)
	}

	rows = f.waitForScheduleRows(ctxA, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "schedule_id",
		SortDir:    htmlutil.SortAsc,
		Filters:    map[string]string{"schedule_id": "renamed"},
	}, 1)
	if got := rows[0]["schedule_id"]; got != renamedDisplayID {
		t.Errorf("renamed filtered schedule_id = %v, want %s", got, renamedDisplayID)
	}
}

func TestSchedulesTableProvider_DefaultTenantIncludesMissingTenantUUID(t *testing.T) {
	f := newSchedulesUIFixture(t)

	tenantB := uuid.MustParse("22222222-2222-2222-2222-222222222222")
	defaultCtx := tenant.NewContext(f.ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenant.DefaultTenantUUID},
		TenantID:        tenant.DefaultTenantID,
	})
	prefix := "test-schedule-default-tenant-" + t.Name() + "-"

	defaultAttrID := prefix + "default-attr"
	scopedDefaultDisplayID := prefix + "scoped-default"
	scopedDefaultID := tenant.DefaultTenantID + ":" + tenant.DefaultTenantUUID.String() + ":" + scopedDefaultDisplayID
	missingTenantID := prefix + "missing-tenant"
	tenantBID := "tenant-b:" + tenantB.String() + ":" + prefix + "tenant-b"
	legacyTenantBID := "tenant-b:" + prefix + "legacy-tenant-b"
	defaultAttrs := sdktemporal.NewSearchAttributes(
		sdktemporal.NewSearchAttributeKeyKeyword(core.SearchAttributeTenantUUID).ValueSet(tenant.DefaultTenantUUID.String()),
	)
	tenantBAttrs := sdktemporal.NewSearchAttributes(
		sdktemporal.NewSearchAttributeKeyKeyword(core.SearchAttributeTenantUUID).ValueSet(tenantB.String()),
	)

	f.createScheduleWithSearchAttributes(defaultAttrID, "test-noop-workflow", "test-schedules-ui-default", defaultAttrs)
	f.createScheduleWithSearchAttributes(scopedDefaultID, "test-noop-workflow", "test-schedules-ui-default", defaultAttrs)
	f.createScheduleWithSearchAttributes(missingTenantID, "test-noop-workflow", "test-schedules-ui-default", sdktemporal.SearchAttributes{})
	f.createScheduleWithSearchAttributes(tenantBID, "test-noop-workflow", "test-schedules-ui-tenant-b", tenantBAttrs)
	f.createScheduleWithSearchAttributes(legacyTenantBID, "test-noop-workflow", "test-schedules-ui-tenant-b", sdktemporal.SearchAttributes{})

	rows := f.waitForScheduleRows(defaultCtx, htmlutil.TableRequest{
		Page:       1,
		PageSize:   10,
		SortColumn: "schedule_id",
		SortDir:    htmlutil.SortAsc,
		Filters:    map[string]string{"schedule_id": prefix},
	}, 3)
	gotIDs := map[any]bool{}
	for _, row := range rows {
		gotIDs[row["schedule_id"]] = true
	}
	if !gotIDs[defaultAttrID] {
		t.Errorf("default tenant schedule %q missing from rows %v", defaultAttrID, gotIDs)
	}
	if !gotIDs[scopedDefaultDisplayID] {
		t.Errorf("scoped default tenant schedule %q missing from rows %v", scopedDefaultDisplayID, gotIDs)
	}
	if !gotIDs[missingTenantID] {
		t.Errorf("missing-TenantUUID schedule %q missing from default rows %v", missingTenantID, gotIDs)
	}
	if gotIDs[tenantBID] {
		t.Errorf("tenant B schedule %q appeared on default tenant page", tenantBID)
	}
	if gotIDs[legacyTenantBID] {
		t.Errorf("legacy tenant B schedule %q appeared on default tenant page", legacyTenantBID)
	}
}

func TestSchedulesTableProvider_FullScheduleIDDrivesRecentRuns(t *testing.T) {
	f := newSchedulesUIFixture(t)

	const taskQueue = "test-schedules-ui-full-id"
	const workflowName = "test-noop-workflow-full-id"

	w := worker.NewTemporalWorker(f.tc, taskQueue)
	w.RegisterWorkflow(workflowName, func(ctx workflow.Context) error {
		return nil
	})
	stop, startErr := w.Start()
	if startErr != nil {
		t.Fatalf("failed to start worker: %v", startErr)
	}
	t.Cleanup(stop)

	tenantA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	ctxA := tenant.NewContext(f.ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantA},
		TenantID:        "tenant-a",
	})
	displayID := "test-schedule-full-id-" + t.Name() + "-owned-'quoted"
	fullID := "tenant-a:" + tenantA.String() + ":" + displayID
	tenantAAttrs := sdktemporal.NewSearchAttributes(
		sdktemporal.NewSearchAttributeKeyKeyword(core.SearchAttributeTenantUUID).ValueSet(tenantA.String()),
	)

	f.createScheduleWithSearchAttributes(fullID, workflowName, taskQueue, tenantAAttrs)
	f.triggerScheduledRunAndWait(fullID)

	rows := f.waitForScheduleRows(ctxA, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters:  map[string]string{"schedule_id": displayID},
	}, 1)
	if got := rows[0]["schedule_id"]; got != displayID {
		t.Errorf("schedule_id = %v, want %s", got, displayID)
	}
	runs, ok := rows[0]["recent_runs"].([]scheduleRunInfo)
	if !ok || len(runs) == 0 {
		t.Fatal("expected full schedule ID to find recent runs")
	}
}

func TestSchedulesListHandlerPreservesTenantQueryParam(t *testing.T) {
	f := newSchedulesUIFixture(t)

	tenantA := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	ctxA := tenant.NewContext(f.ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantA},
		TenantID:        "tenant-a",
	})
	req := httptest.NewRequest(http.MethodGet, "/workflows/schedules?"+router.TenantQueryParam+"=tenant-a", nil).WithContext(ctxA)
	rr := httptest.NewRecorder()

	f.tui.schedulesListHandler(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rr.Code, http.StatusOK, rr.Body.String())
	}
	hiddenInput := `name="` + router.TenantQueryParam + `" value="tenant-a"`
	if !strings.Contains(rr.Body.String(), hiddenInput) {
		t.Fatalf("response missing preserved tenant hidden input %q", hiddenInput)
	}
}

func TestSchedulesTableProvider_RecentRuns(t *testing.T) {
	f := newSchedulesUIFixture(t)

	const taskQueue = "test-schedules-ui"
	const workflowName = "test-noop-workflow"

	w := worker.NewTemporalWorker(f.tc, taskQueue)
	w.RegisterWorkflow(workflowName, func(ctx workflow.Context) error {
		return nil
	})
	stop, startErr := w.Start()
	if startErr != nil {
		t.Fatalf("failed to start worker: %v", startErr)
	}
	t.Cleanup(stop)

	scheduleID := "test-schedule-" + t.Name()
	f.createSchedule(scheduleID, workflowName, taskQueue)
	f.triggerScheduledRunAndWait(scheduleID)

	rows, _ := f.listSchedulesWithContext(f.ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 100,
		Filters:  map[string]string{"schedule_id": scheduleID},
	})
	if len(rows) == 0 {
		t.Fatalf("no rows for schedule %q", scheduleID)
	}
	runs, ok := rows[0]["recent_runs"].([]scheduleRunInfo)
	if !ok || len(runs) == 0 {
		t.Fatal("expected at least one recent run, got none")
	}
	run := runs[0]
	if run.Status != "COMPLETED" {
		t.Errorf("expected recent run status COMPLETED, got %q", run.Status)
	}
	if run.WorkflowID == "" {
		t.Error("expected non-empty WorkflowID on recent run")
	}
	if run.TemporalURL == "" {
		t.Error("expected non-empty TemporalURL on recent run")
	}
}

func TestSchedulesListHandlerEscapesRecentRunWorkflowID(t *testing.T) {
	f := newSchedulesUIFixture(t)

	const taskQueue = "test-schedules-ui-escape"
	const workflowName = "test-noop-workflow"

	w := worker.NewTemporalWorker(f.tc, taskQueue)
	w.RegisterWorkflow(workflowName, func(ctx workflow.Context) error {
		return nil
	})
	stop, startErr := w.Start()
	if startErr != nil {
		t.Fatalf("failed to start worker: %v", startErr)
	}
	t.Cleanup(stop)

	scheduleID := "test-schedule-<img src=x>"
	f.createSchedule(scheduleID, workflowName, taskQueue)
	f.triggerScheduledRunAndWait(scheduleID)

	req := httptest.NewRequest(http.MethodGet, "/workflows/schedules?filter_schedule_id="+url.QueryEscape(scheduleID), nil).WithContext(f.ctx)
	rr := httptest.NewRecorder()

	f.tui.schedulesListHandler(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", rr.Code, http.StatusOK, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "recent-run-tooltip-") {
		t.Fatal("response has no recent run tooltip")
	}
	if strings.Contains(rr.Body.String(), "<img src=x>") {
		t.Error("workflow ID injected markup into the recent run tooltip")
	}
	if !strings.Contains(rr.Body.String(), `">test-schedule-&lt;img src=x&gt;-`) {
		t.Error("recent run tooltip does not show the escaped workflow ID")
	}
}

func TestSchedulesTableProvider_TotalItemsExceedsPage(t *testing.T) {
	f := newSchedulesUIFixture(t)

	prefix := "test-schedule-count-" + t.Name() + "-"
	const numSchedules = 3
	for i := range numSchedules {
		f.createSchedule(fmt.Sprintf("%s%d", prefix, i), "test-noop-workflow", "test-schedules-ui-count")
	}

	const pageSize = 1
	rows, total := f.listSchedulesWithContext(f.ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: pageSize,
		Filters:  map[string]string{"schedule_id": prefix},
	})
	if total != numSchedules {
		t.Errorf("total = %d, want %d (total filtered, not page slice)", total, numSchedules)
	}
	if len(rows) != pageSize {
		t.Errorf("len(rows) = %d, want %d (page size)", len(rows), pageSize)
	}
}

func TestSchedulesTableProvider_PausedSchedule(t *testing.T) {
	f := newSchedulesUIFixture(t)

	id := "test-schedule-paused-" + t.Name()
	f.createSchedule(id, "test-noop-workflow", "test-schedules-ui-paused")
	if err := f.tc.ScheduleClient().GetHandle(f.ctx, id).Pause(f.ctx, client.SchedulePauseOptions{}); err != nil {
		t.Fatalf("pause schedule %s: %v", id, err)
	}

	rows, _ := f.listSchedulesWithContext(f.ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 1,
		Filters:  map[string]string{"schedule_id": id},
	})
	if len(rows) == 0 {
		t.Fatalf("no rows for schedule %q", id)
	}
	if got := rows[0]["status"]; got != "PAUSED" {
		t.Errorf("status = %v, want PAUSED", got)
	}
	if got := rows[0]["is_paused"]; got != true {
		t.Errorf("is_paused = %v, want true", got)
	}
}

func TestSchedulesTableProvider_StatusFilter(t *testing.T) {
	f := newSchedulesUIFixture(t)

	prefix := "test-schedule-statusfilter-" + t.Name() + "-"
	runningID := prefix + "running"
	pausedID := prefix + "paused"
	f.createSchedule(runningID, "test-noop-workflow", "test-schedules-ui-statusfilter")
	f.createSchedule(pausedID, "test-noop-workflow", "test-schedules-ui-statusfilter")
	if err := f.tc.ScheduleClient().GetHandle(f.ctx, pausedID).Pause(f.ctx, client.SchedulePauseOptions{}); err != nil {
		t.Fatalf("pause schedule %s: %v", pausedID, err)
	}

	rows, _ := f.listSchedulesWithContext(f.ctx, htmlutil.TableRequest{
		Page:     1,
		PageSize: 10,
		Filters: map[string]string{
			"schedule_id": prefix,
			"status":      "PAUSED",
		},
	})
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1 (running schedule should be filtered out)", len(rows))
	}
	if got := rows[0]["schedule_id"]; got != pausedID {
		t.Errorf("schedule_id = %v, want %s", got, pausedID)
	}
}
