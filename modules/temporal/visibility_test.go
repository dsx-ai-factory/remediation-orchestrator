// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporal

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type visibilityClient struct {
	client.Client
	description *workflowservice.DescribeWorkflowExecutionResponse
	page        *workflowservice.ListWorkflowExecutionsResponse
	request     *workflowservice.ListWorkflowExecutionsRequest
	err         error
}

func (c *visibilityClient) DescribeWorkflowExecution(_ context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if workflowID != "workflow" || runID != "run" {
		return nil, errors.New("wrong execution requested")
	}
	return c.description, c.err
}

func (c *visibilityClient) ListWorkflow(_ context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	c.request = req
	return c.page, c.err
}

func testExecution(id uuid.UUID) *workflowpb.WorkflowExecutionInfo {
	return &workflowpb.WorkflowExecutionInfo{
		Execution:       &commonpb.WorkflowExecution{WorkflowId: "workflow", RunId: "run"},
		Type:            &commonpb.WorkflowType{Name: core.ScriptWorkflowName},
		Status:          enums.WORKFLOW_EXECUTION_STATUS_RUNNING,
		FirstRunId:      "first",
		ParentExecution: &commonpb.WorkflowExecution{WorkflowId: "parent", RunId: "parent-run"},
		RootExecution:   &commonpb.WorkflowExecution{WorkflowId: "root", RunId: "root-run"},
		StartTime:       timestamppb.New(time.Unix(10, 123)),
		SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
			core.SearchAttributeTenantUUID:         {Data: []byte(fmt.Sprintf("%q", id.String()))},
			core.SearchAttributeScriptWorkflowName: {Data: []byte(`"example.star/main"`)},
		}},
	}
}

func visibilityContext(ctx context.Context, id uuid.UUID) context.Context {
	return tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(ctx, id.String()), "test")
}

func TestDescribeRun(t *testing.T) {
	a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
	id := uuid.New()
	ctx := visibilityContext(t.Context(), id)
	args := describeWorkflowArgs{WorkflowID: "workflow", RunID: "run"}
	info := testExecution(id)
	resp := &workflowservice.DescribeWorkflowExecutionResponse{
		WorkflowExecutionInfo: info,
		PendingChildren:       []*workflowpb.PendingChildExecutionInfo{{}},
		PendingActivities:     []*workflowpb.PendingActivityInfo{{}},
		PendingWorkflowTask:   &workflowpb.PendingWorkflowTaskInfo{},
	}
	tc := &visibilityClient{description: resp}
	d, err := a.describeRun(ctx, tc, args)
	if err != nil {
		t.Fatal(err)
	}
	if d.Status != "Running" || d.CancelRequested != nil || d.CloseTime != nil || d.PendingActivityCount != 1 || d.PendingChildCount != 1 || !d.PendingWorkflowTask {
		t.Fatalf("missing cancellation information or pending work: %+v", d)
	}
	if d.FirstRunID != "first" || d.ParentRunID != "parent-run" || d.RootRunID != "root-run" || d.ScriptWorkflowName != "example.star/main" || d.StartTime.Nanosecond() != 123 {
		t.Fatalf("execution summary: %+v", d.WorkflowExecution)
	}
	for _, requested := range []bool{false, true} {
		resp.WorkflowExtendedInfo = &workflowpb.WorkflowExecutionExtendedInfo{CancelRequested: requested}
		d, err = a.describeRun(ctx, tc, args)
		if err != nil || d.CancelRequested == nil || *d.CancelRequested != requested || d.Status != "Running" {
			t.Fatalf("cancel_requested=%t: %+v, %v", requested, d, err)
		}
	}
	info.Status = enums.WORKFLOW_EXECUTION_STATUS_TERMINATED
	info.CloseTime = timestamppb.New(time.Unix(20, 0))
	d, err = a.describeRun(ctx, tc, args)
	if err != nil || d.Status != "Terminated" || d.CloseTime.Unix() != 20 {
		t.Fatalf("closed run: %+v, %v", d, err)
	}
	info.Execution.RunId = "replacement"
	if _, err = a.describeRun(ctx, tc, args); err == nil {
		t.Fatal("accepted a different run")
	}
	resp.WorkflowExecutionInfo = testExecution(uuid.New())
	for _, cause := range []error{nil, serviceerror.NewNotFound("missing")} {
		tc.err = cause
		d, err = a.describeRun(ctx, tc, args)
		var appErr *temporal.ApplicationError
		if d != nil || !errors.As(err, &appErr) || appErr.Type() != "not_found" || !appErr.NonRetryable() {
			t.Fatalf("foreign or missing run: %+v, %v", d, err)
		}
	}
}

func TestListRuns(t *testing.T) {
	a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
	id := uuid.New()
	ctx := visibilityContext(t.Context(), id)
	args := listWorkflowsArgs{
		PageSize:           2,
		ScriptWorkflowName: "example.star/main",
		Hostname:           "a'b",
		Status:             "Running",
		StartedAfter:       "2026-01-01T01:00:00+01:00",
	}
	tc := &visibilityClient{page: &workflowservice.ListWorkflowExecutionsResponse{
		Executions:    []*workflowpb.WorkflowExecutionInfo{testExecution(uuid.New()), {}},
		NextPageToken: []byte("next"),
	}}
	page, err := a.listRuns(ctx, tc, args)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Executions) != 0 || page.NextPageToken == "" || tc.request.PageSize != 2 {
		t.Fatalf("filtered page: %+v", page)
	}
	for _, clause := range []string{id.String(), "WorkflowType = 'script-workflow'", "ScriptWorkflowName = 'example.star/main'", "ExecutionStatus = 'Running'", "Hostname = 'a''b'", "StartTime >= '2026-01-01T00:00:00Z'"} {
		if !strings.Contains(tc.request.Query, clause) {
			t.Errorf("missing %q in %s", clause, tc.request.Query)
		}
	}
	args.PageToken = page.NextPageToken
	tc.page = &workflowservice.ListWorkflowExecutionsResponse{Executions: []*workflowpb.WorkflowExecutionInfo{testExecution(id)}}
	page, err = a.listRuns(ctx, tc, args)
	if err != nil {
		t.Fatal(err)
	}
	if string(tc.request.NextPageToken) != "next" || len(page.Executions) != 1 || page.Executions[0].RunID != "run" || page.NextPageToken != "" {
		t.Fatalf("last page: %+v", page)
	}
	if _, err = a.visibilityRequest(visibilityContext(t.Context(), uuid.New()), args); err == nil {
		t.Error("accepted token from another tenant")
	}
	args.Status = "Completed"
	if _, err = a.visibilityRequest(ctx, args); err == nil {
		t.Error("accepted token from another filter")
	}
	args.PageToken = ""
	tc.err = context.DeadlineExceeded
	if page, err = a.listRuns(ctx, tc, args); page != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("failed read: %+v, %v", page, err)
	}
}

func TestVisibilityBounds(t *testing.T) {
	mod := &Module{}
	a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeSingle)}
	for _, blank := range []string{"", "  "} {
		if _, err := mod.describeWorkflow(nil, blank, "run"); err == nil {
			t.Error("accepted blank workflow ID")
		}
		if _, err := mod.describeWorkflow(nil, "workflow", blank); err == nil {
			t.Error("accepted blank run ID")
		}
	}

	for _, args := range []listWorkflowsArgs{
		{PageSize: 0},
		{PageSize: 101},
		{PageSize: -1},
		{PageSize: 1, Status: "typo"},
		{PageSize: 1, PageToken: "!"},
		{PageSize: 1, StartedBefore: "yesterday"},
		{PageSize: 1, ClosedAfter: "2026-02-01T00:00:00Z", ClosedBefore: "2026-01-01T00:00:00Z"},
	} {
		if _, err := a.visibilityRequest(t.Context(), args); err == nil {
			t.Errorf("accepted invalid filters: %+v", args)
		}
	}
}

func TestVisibilityRequiresCompleteTenantInMultiMode(t *testing.T) {
	a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
	for _, ctx := range []context.Context{
		t.Context(),
		tenantcontext.WithTenantUUIDInContext(t.Context(), testScheduleTenantUUID),
		tenantcontext.WithTenantIDInContext(t.Context(), testScheduleTenantID),
	} {
		var appErr *temporal.ApplicationError
		if _, err := a.describeRun(ctx, nil, describeWorkflowArgs{WorkflowID: "workflow", RunID: "run"}); !errors.As(err, &appErr) || appErr.Type() != "invalid_tenant" || !appErr.NonRetryable() {
			t.Fatalf("describe with incomplete tenant: %v", err)
		}
		if _, err := a.listRuns(ctx, nil, listWorkflowsArgs{PageSize: 1}); !errors.As(err, &appErr) || appErr.Type() != "invalid_tenant" || !appErr.NonRetryable() {
			t.Fatalf("list with incomplete tenant: %v", err)
		}
	}
}

func TestVisibilityUsesActorTenant(t *testing.T) {
	actor, propagated := uuid.New(), uuid.New()
	ctx := identity.WithIdentity(visibilityContext(t.Context(), propagated), identity.Identity{
		TenantIdentity: identity.TenantIdentity{TenantID: "actor", TenantUUID: actor.String()},
	})
	a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti)}
	owned, other := testExecution(actor), testExecution(propagated)
	other.Execution.WorkflowId = "other"
	tc := &visibilityClient{
		description: &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: owned},
		page:        &workflowservice.ListWorkflowExecutionsResponse{Executions: []*workflowpb.WorkflowExecutionInfo{other, owned}},
	}
	args := describeWorkflowArgs{WorkflowID: "workflow", RunID: "run"}
	if _, err := a.describeRun(ctx, tc, args); err != nil {
		t.Fatalf("actor-owned run rejected: %v", err)
	}
	tc.description.WorkflowExecutionInfo = testExecution(propagated)
	requireHiddenRun(t, a, ctx, tc)
	page, err := a.listRuns(ctx, tc, listWorkflowsArgs{PageSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tc.request.Query, "TenantUUID = '"+actor.String()+"'") || strings.Contains(tc.request.Query, propagated.String()) {
		t.Fatalf("wrong tenant predicate: %s", tc.request.Query)
	}
	if len(page.Executions) != 1 || page.Executions[0].WorkflowID != "workflow" {
		t.Fatalf("expected only the actor's run: %+v", page.Executions)
	}
}

func requireHiddenRun(t *testing.T, a *activities, ctx context.Context, tc *visibilityClient) {
	t.Helper()
	d, err := a.describeRun(ctx, tc, describeWorkflowArgs{WorkflowID: "workflow", RunID: "run"})
	var appErr *temporal.ApplicationError
	if d != nil || !errors.As(err, &appErr) || appErr.Type() != "not_found" || !appErr.NonRetryable() {
		t.Fatalf("expected hidden run, got %+v, %v", d, err)
	}
}

func TestDefaultTenantVisibility(t *testing.T) {
	for _, mode := range []workflowexec.Mode{workflowexec.ModeSingle, workflowexec.ModeMulti} {
		t.Run(string(mode), func(t *testing.T) {
			a := &activities{tenantWorkflowExecutor: workflowexec.NewTenantExecutor(mode)}
			ctx := t.Context()
			if mode == workflowexec.ModeMulti {
				ctx = tenantcontext.WithTenantIDInContext(tenantcontext.WithTenantUUIDInContext(ctx, tenant.DefaultTenantUUID.String()), tenant.DefaultTenantID)
			}
			tagged, legacy, foreign := testExecution(tenant.DefaultTenantUUID), testExecution(tenant.DefaultTenantUUID), testExecution(uuid.New())
			tagged.Execution.WorkflowId = "tagged"
			foreign.Execution.WorkflowId = "foreign"
			legacy.SearchAttributes = nil
			tc := &visibilityClient{
				description: &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: legacy},
				page:        &workflowservice.ListWorkflowExecutionsResponse{Executions: []*workflowpb.WorkflowExecutionInfo{tagged, legacy, foreign}},
			}
			page, err := a.listRuns(ctx, tc, listWorkflowsArgs{PageSize: 3})
			if err != nil {
				t.Fatal(err)
			}
			if mode == workflowexec.ModeMulti {
				if !strings.Contains(tc.request.Query, "TenantUUID = '"+tenant.DefaultTenantUUID.String()+"'") || strings.Contains(tc.request.Query, "IS NULL") {
					t.Fatalf("expected exact tenant predicate: %s", tc.request.Query)
				}
				if len(page.Executions) != 1 || page.Executions[0].WorkflowID != "tagged" {
					t.Fatalf("expected only tagged run: %+v", page.Executions)
				}
				requireHiddenRun(t, a, ctx, tc)
			} else {
				if strings.Contains(tc.request.Query, "TenantUUID") || len(page.Executions) != 2 || page.Executions[0].WorkflowID != "tagged" || page.Executions[1].WorkflowID != "workflow" {
					t.Fatalf("expected tagged and legacy runs: %s, %+v", tc.request.Query, page.Executions)
				}
				if _, err := a.describeRun(ctx, tc, describeWorkflowArgs{WorkflowID: "workflow", RunID: "run"}); err != nil {
					t.Fatalf("legacy run rejected: %v", err)
				}
			}
			tc.description.WorkflowExecutionInfo = testExecution(uuid.New())
			requireHiddenRun(t, a, ctx, tc)
		})
	}
}

func TestCurrentWorkflowInfoHistory(t *testing.T) {
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetCurrentHistoryLength(37)
	env.SetCurrentHistorySize(8192)
	env.SetContinueAsNewSuggested(true)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		info, err := currentWorkflowInfo(ctx)
		if err != nil {
			return err
		}
		if info["history_length"] != 37 || info["history_size_bytes"] != 8192 || info["continue_as_new_suggested"] != true {
			return fmt.Errorf("unexpected workflow history metadata: %v", info)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

func TestStarlarkWorkflowVisibility(t *testing.T) {
	tc := temporaltest.GetSharedTemporal(t, temporaltest.WithContextPropagators(tenantcontext.NewPropagator())).GetClient()
	w := worker.NewTemporalWorker(tc, "visibility-test")
	mod, err := NewModule("", "", workflowexec.NewTenantExecutor(workflowexec.ModeSingle), w)
	if err != nil {
		t.Fatal(err)
	}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("temporal", mod),
	))
	w.RegisterWorkflow(core.ScriptWorkflowName, func(ctx workflow.Context) error {
		session, loadErr := rt.LoadScript(&scriptrt.Script{Name: "visibility.star", Contents: `
def main():
    info = temporal.workflow_info()
    if info["workflow_id"] != temporal.workflow_id() or info["run_id"] != temporal.run_id():
        fail("wrong workflow identity")
    if info["history_length"] <= 0 or info["history_size_bytes"] < 0 or info["continue_as_new_suggested"] != False:
        fail("unexpected history metadata for a new run")
    run = temporal.describe_workflow(info["workflow_id"], info["run_id"])
    if run.status != "Running" or run.close_time != None or run.run_id != info["run_id"]:
        fail("wrong run")
    page, token = temporal.list_workflows(status="Completed", page_size=1)
    if page or token:
        fail("unexpected completed workflow")
`}, scriptrt.WithWorkflowContext(ctx))
		if loadErr != nil {
			return loadErr
		}
		main, getErr := session.GetGlobal("main")
		if getErr != nil {
			return getErr
		}
		_, execErr := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return execErr
	})
	stop, err := w.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.DefaultTenantUUID.String())
	run, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "visibility", TaskQueue: w.TaskQueue(), WorkflowRunTimeout: 30 * time.Second}, core.ScriptWorkflowName)
	if err != nil {
		t.Fatal(err)
	}
	if err = run.Get(ctx, nil); err != nil {
		t.Fatal(err)
	}
}
