// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline/pipelinetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestPhaseResetHostnames(t *testing.T) {
	got, err := phaseResetHostnames("node[01,03-04],node01,Node01")
	if err != nil || !slices.Equal(got, []string{"Node01", "node01", "node03", "node04"}) {
		t.Fatal(got, err)
	}
	if got, err = phaseResetHostnames("n[0001-8000]"); err != nil || len(got) != 8000 {
		t.Fatal(len(got), err)
	}
	for _, raw := range []string{"", ",n", "n,", "n, ,m", "n,\u00a0,m", "n[1,\u00a0,2]", "n[1,,2]", "n[,1]", "n[1,]", "n[]", "n[1-", "n[3-1]", "n[0001-8001]", "n[0001-8000],n0001"} {
		if _, err = phaseResetHostnames(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestPhaseResetSelection(t *testing.T) {
	var locations []topology.NodeLocation
	for i := 1; i <= 24; i++ {
		d := "domain01"
		if i >= 9 && i <= 16 {
			d = "domain02"
		}
		locations = append(locations, topology.NodeLocation{NodeName: fmt.Sprintf("node%02d", i), RackName: fmt.Sprintf("rack%d", (i-1)/4), DomainName: d})
	}
	locations = append(locations, locations[0], topology.NodeLocation{NodeName: "fake001", DomainName: "domain01"})
	hierarchy, err := topology.NewHierarchy(locations)
	if err != nil {
		t.Fatal(err)
	}
	provider := &mockTopologyProvider{hierarchy: hierarchy}
	registry := newMockNodeRegistryProvider().
		AddNodeWithSync("", "node01", "old", noderegistry.SyncStatusStale).
		AddNode("", "node01", "current").
		AddNodeWithSync("", "node02", "stale-only", noderegistry.SyncStatusStale).
		AddNode("", "node03", "a").AddNode("", "node03", "b").
		AddNode("", "node04", "four").AddNode("", "node09", "nine").AddNode("", "node17", "seventeen").
		AddNode("", "node05", "four").AddNode("", "outside", "outside")
	registry.nodes["/node03/b"].UpdatedAt = time.Now()
	m := &Module{topologyProvider: provider, nodeRegistryProvider: registry}
	lookup := (&screentestActivities{module: m}).phaseResetDomains
	m.phaseResetDomainsFn = temporalutil.RegisterActivity(worker.NewMockWorker(), "screentest", "phase_reset_domains", lookup, temporalutil.DefaultFastTimeout)
	for _, tc := range []struct{ raw, reason string }{
		{"node[01-03],node17,node09,node01", ""},
		{"node01,node07", "node07"},
		{"node01,outside", "outside"},
		{"node04,node05", "four"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.RegisterActivityWithOptions(lookup, activity.RegisterOptions{Name: "screentest/phase_reset_domains"})
			var domains []pipeline.PhaseResetDomain
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				var resolveErr error
				domains, resolveErr = m.phaseResetSelection(ctx, tc.raw)
				return resolveErr
			})
			workflowErr := env.GetWorkflowError()
			if tc.reason != "" {
				if workflowErr == nil || !strings.Contains(workflowErr.Error(), tc.reason) || len(domains) != 0 {
					t.Fatalf("domains = %+v, err = %v", domains, workflowErr)
				}
				return
			}
			want := []pipeline.PhaseResetDomain{
				{Name: "domain01", Total: 16, Targets: []pipeline.PhaseResetTarget{
					{Hostname: "node01", DatacenterNodeID: "current"},
					{Hostname: "node02", DatacenterNodeID: "stale-only"},
					{Hostname: "node03", DatacenterNodeID: "b"},
					{Hostname: "node17", DatacenterNodeID: "seventeen"},
				}},
				{Name: "domain02", Total: 8, Targets: []pipeline.PhaseResetTarget{{Hostname: "node09", DatacenterNodeID: "nine"}}},
			}
			if workflowErr != nil || provider.hierarchyCalls != 1 || !reflect.DeepEqual(domains, want) {
				t.Fatal(domains, workflowErr)
			}
			result := phaseResetSummary(pipeline.PhaseResetPayload{Phase: pipeline.PhaseMNST, Domains: domains})
			if !reflect.DeepEqual(result["reset_hostnames"], []string{"node01", "node02", "node03", "node09", "node17"}) {
				t.Fatal(result["reset_hostnames"])
			}
			if !reflect.DeepEqual(result["domains"], []map[string]any{
				{"name": "domain01", "selected": 4, "total": 16},
				{"name": "domain02", "selected": 1, "total": 8},
			}) {
				t.Fatal(result["domains"])
			}
		})
	}
}

func TestPhaseResetRequestBindings(t *testing.T) {
	tenant := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.String())
	pool := dbtest.NewMaestroTestDB(t)
	scope := pipeline.PipelineScope{ScriptName: "p.star", EntrypointName: "main"}
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, scope, "example", nil)
	acts := pipeline.NewActivities(pool, nil, nil)
	m := &Module{config: &ModuleConfig{}, nodeRegistryProvider: newMockNodeRegistryProvider().AddNode("", "host", "id")}
	submit := m.ToStarDict(nil, nil).Functions()["pipeline_request_reset_from_phase"]
	if submit == nil || m.ToStarDict(nil, nil).Functions()["pipeline_get_request"] == nil {
		t.Fatal("missing request binding")
	}
	params, paramErr := submit.Params(nil)
	if paramErr != nil || len(params) != 3 || params[0].Name != "pipeline" || params[1].Name != "phase" || params[2].Name != "node_list" {
		t.Fatalf("unexpected script parameters: %v %v", params, paramErr)
	}
	h, err := topology.NewHierarchy([]topology.NodeLocation{{NodeName: "host", DomainName: "domain"}})
	if err != nil {
		t.Fatal(err)
	}
	m.topologyProvider = &mockTopologyProvider{hierarchy: h}
	lookup := (&screentestActivities{module: m}).phaseResetDomains
	w := worker.NewMockWorker()
	m.phaseResetDomainsFn = temporalutil.RegisterActivity(w, "screentest", "phase_reset_domains", lookup, temporalutil.DefaultFastTimeout)
	m.listPipelinesFn = temporalutil.RegisterActivity(w, "screentest", "list_pipelines", acts.ListPipelines, temporalutil.DefaultFastTimeout)
	m.enqueuePipelineRequestFn = temporalutil.RegisterActivity(w, "screentest", "enqueue_pipeline_request", acts.EnqueueRequest, temporalutil.DefaultFastTimeout)
	m.getPipelineRequestFn = temporalutil.RegisterActivity(w, "screentest", "get_pipeline_request", acts.GetRequest, temporalutil.DefaultFastTimeout)
	var ids []uuid.UUID
	for _, actor := range []string{"propagated", "workflow", store.DefaultUser} {
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		bg := ctx
		if actor == "propagated" {
			bg = identity.WithIdentity(bg, identity.ForUser(actor, "session"))
		}
		env.SetWorkerOptions(temporalworker.Options{BackgroundActivityContext: bg})
		env.RegisterActivityWithOptions(lookup, activity.RegisterOptions{Name: "screentest/phase_reset_domains"})
		env.RegisterActivityWithOptions(acts.ListPipelines, activity.RegisterOptions{Name: "screentest/list_pipelines"})
		env.RegisterActivityWithOptions(acts.EnqueueRequest, activity.RegisterOptions{Name: "screentest/enqueue_pipeline_request"})
		env.RegisterActivityWithOptions(acts.GetRequest, activity.RegisterOptions{Name: "screentest/get_pipeline_request"})
		env.ExecuteWorkflow(func(wctx workflow.Context) (string, error) {
			if actor != store.DefaultUser {
				wctx = identity.WithIdentityInWorkflow(wctx, identity.ForWorkflow("workflow"))
			}
			for _, args := range [][3]string{{"", "MNST", "host"}, {"unknown", "MNST", "host"}, {"example", "none", "host"}, {"example", "bad-name", "host"}, {"example", "MNST", "host,missing"}} {
				if _, e := m.requestResetFromPhase(wctx, args[0], args[1], args[2]); e == nil {
					return "", fmt.Errorf("accepted %v", args)
				}
			}
			if _, e := m.getPipelineRequest(wctx, "bad-id"); e == nil {
				return "", fmt.Errorf("accepted malformed ID")
			}
			r, e := m.requestResetFromPhase(wctx, "example", " future_phase ", "host")
			if e != nil {
				return "", e
			}
			if r["kind"] != "reset_from_phase" || r["result"] != nil || r["failure_reason"] != nil || r["payload"] == nil {
				return "", fmt.Errorf("unexpected request: %v", r)
			}
			current, lookupErr := m.getPipelineRequest(wctx, r["request_id"].(string))
			if lookupErr != nil || !reflect.DeepEqual(current, r) || !reflect.DeepEqual(r["payload"], map[string]any{"phase": "FUTURE_PHASE", "reset_hostnames": []string{"host"}, "domains": []map[string]any{{"name": "domain", "selected": 1, "total": 1}}}) {
				return "", fmt.Errorf("request lookup: %v, %v", current, lookupErr)
			}
			return r["request_id"].(string), nil
		})
		var raw string
		if err = env.GetWorkflowResult(&raw); err != nil {
			t.Fatal(err)
		}
		id := uuid.MustParse(raw)
		if slices.Contains(ids, id) {
			t.Fatalf("duplicate id %s", id)
		}
		ids = append(ids, id)
		got, e := acts.GetRequest(ctx, pipeline.GetRequestArgs{RequestID: id})
		if e != nil || got.RequestedBy != actor || got.Kind != pipeline.RequestResetFromPhase {
			t.Fatalf("request = %+v, %v", got, e)
		}
	}
	rows, err := pool.Query(ctx, `SELECT count(*) FROM screentest_pipeline_requests WHERE tenant_uuid=@tenant`, pgx.NamedArgs{"tenant": tenant})
	if err != nil {
		t.Fatal(err)
	}
	n, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
	if err != nil || n != 3 {
		t.Fatal(n, err)
	}
	other := tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString())
	_, foreign := acts.GetRequest(other, pipeline.GetRequestArgs{RequestID: ids[0]})
	_, unknown := acts.GetRequest(ctx, pipeline.GetRequestArgs{RequestID: uuid.New()})
	if foreign == nil || unknown == nil || foreign.Error() != unknown.Error() {
		t.Fatal(foreign, unknown)
	}
	reason := "removed phase"
	at := time.Now().UTC()
	for _, kind := range []string{pipeline.RequestResetFromPhase, "unsupported"} {
		result := pipelineRequestResult(&pipeline.Request{EnqueueRequestArgs: pipeline.EnqueueRequestArgs{Kind: kind, Payload: []byte(`{"internal":"value"}`)}, Status: pipeline.RequestStatusFailed, ProcessedAt: &at, FailureReason: &reason})
		if result["status"] != "failed" || result["failure_reason"] != reason || result["processed_at"] != at.Format(time.RFC3339Nano) || result["result"] != nil || result["payload"] != nil {
			t.Fatal(result)
		}
	}
}
