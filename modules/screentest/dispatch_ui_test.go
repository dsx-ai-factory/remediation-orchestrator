// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/mocks"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

type requestFactGraph struct {
	knowledge.Graph
	facts        []*knowledge.Fact
	err          error
	beforeInsert func(context.Context, []*knowledge.Fact)
}

func (g *requestFactGraph) Insert(ctx context.Context, facts []*knowledge.Fact, _ ...knowledge.InsertOption) (*knowledge.InsertStats, error) {
	g.beforeInsert(ctx, facts)
	g.facts = append(g.facts, facts...)
	return nil, g.err
}

func TestHandleScreenTestStartDispatchGrouping(t *testing.T) {
	logger := slogt.New(t)
	registrationModule := &Module{config: &ModuleConfig{}}
	runtime := scriptrt.NewRuntimeWithModules(logger, scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("screentest", scriptrt.ModuleFunc(registrationModule.Doc(), func(session *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict {
			return registrationModule.ToStarDict(session, logger)
		}, registrationModule.StarTypes()...)),
	))
	mainStore := mockstore.NewMockStore(mockstore.MockStoreData{})
	script, err := mainStore.AddNewScript(t.Context(), "dispatch.star", "def dispatch():\n    pass\n\nscreentest.validator(register_workflow(dispatch))\n", "test-user")
	if err != nil {
		t.Fatalf("add script: %v", err)
	}
	session, err := runtime.LoadScript(script)
	if err != nil {
		t.Fatalf("load script: %v", err)
	}
	if err := core.PersistEntrypoints(t.Context(), mainStore, session); err != nil {
		t.Fatalf("persist entrypoints: %v", err)
	}
	pool := dbtest.NewMaestroTestDB(t)
	registry := newMockNodeRegistryProvider().AddNodeWithCategories("node-a", "node-id-a", nil)
	tests := []struct {
		name               string
		phases             []FixedPhaseConfig
		sieve              *SieveConfig
		startErr           error
		factErr            error
		wantErr            string
		factDrivenDisabled bool
	}{
		{
			name:    "individual grouping",
			phases:  []FixedPhaseConfig{{PhaseName: "Individual", PhaseType: "individual"}},
			wantErr: "requires exactly one fixed phase with single grouping",
		},
		{
			name: "multiple phases",
			phases: []FixedPhaseConfig{
				{PhaseName: "First", PhaseType: fixedPhaseTypeSingle},
				{PhaseName: "Second", PhaseType: fixedPhaseTypeSingle},
			},
			wantErr: "requires exactly one fixed phase with single grouping",
		},
		{
			name:    "sieve regrouping",
			phases:  []FixedPhaseConfig{{PhaseName: "Single", PhaseType: fixedPhaseTypeSingle}},
			sieve:   &SieveConfig{SieveEnabled: true},
			wantErr: "does not support sieve regrouping",
		},
		{name: "omitted phases default to single grouping"},
		{
			name:   "disabled sieve",
			phases: []FixedPhaseConfig{{PhaseName: "Single", PhaseType: fixedPhaseTypeSingle}},
			sieve:  &SieveConfig{},
		},
		{
			name:     "workflow start fails",
			startErr: errors.New("Temporal unavailable"),
			wantErr:  "Failed to start workflow",
		},
		{
			name:    "fact write fails",
			factErr: errors.New("knowledge graph unavailable"),
		},
		{name: "fact-driven recording disabled", factDrivenDisabled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requestTenant := uuid.New()
			ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), requestTenant.String())
			ctx = tenantcontext.WithTenantIDInContext(ctx, "dispatch-test")
			const requestPrefix = "dispatch-request"
			wantRequests := 0
			if !tt.factDrivenDisabled && (tt.wantErr == "" || tt.startErr != nil) {
				wantRequests = 1
			}
			var starts []ScreenTestOptions
			var requestID uuid.UUID
			var savedRequest struct {
				Options                ScreenTestOptions `json:"options"`
				CustomWorkflowIDPrefix string            `json:"custom_workflow_id_prefix"`
			}
			graph := &requestFactGraph{
				err: tt.factErr,
				beforeInsert: func(factCtx context.Context, facts []*knowledge.Fact) {
					if len(facts) != 1 {
						t.Fatalf("fact write has %d facts, want 1", len(facts))
					}
					if got := tenantcontext.ResolveUUIDFromContext(factCtx); got == nil || *got != requestTenant {
						t.Fatalf("fact write tenant = %v, want %v", got, requestTenant)
					}
					fact := facts[0]
					var err error
					requestID, err = uuid.Parse(fact.SystemKey)
					if err != nil {
						t.Fatalf("request fact key = %q, want a request UUID", fact.SystemKey)
					}
					if err := pool.QueryRow(t.Context(), `
						SELECT options FROM screentest_requests
						WHERE tenant_uuid = $1 AND request_id = $2 AND fact_published_at IS NULL
					`, requestTenant, requestID).Scan(&savedRequest); err != nil {
						t.Fatalf("load saved request before publishing fact: %v", err)
					}
					if savedRequest.CustomWorkflowIDPrefix != requestPrefix {
						t.Errorf("saved workflow ID prefix = %q, want %q", savedRequest.CustomWorkflowIDPrefix, requestPrefix)
					}
					wantProperties := []knowledge.Property{
						{Type: "fact_type", Value: "requested"},
						{Type: "request_id", Value: fact.SystemKey},
						{Type: "script_name", Value: script.Name},
						{Type: "entrypoint_name", Value: createEntrypointName("dispatch")},
					}
					if fact.System != "screentest" || !slices.Equal(fact.Properties, wantProperties) {
						t.Errorf("request fact = %+v, want a screentest fact with properties %v", fact, wantProperties)
					}
				},
			}
			temporalClient := &mockTemporalClient{
				Client: mocks.NewClient(t),
				ExecuteWorkflowFunc: func(_ context.Context, _ client.StartWorkflowOptions, workflowType any, args ...any) (client.WorkflowRun, error) {
					if workflowType != ScreenTestOrchestrationWorkflowName || len(args) != 1 {
						t.Fatalf("workflow start = (%v, %v), want orchestration with one options argument", workflowType, args)
					}
					if len(graph.facts) != wantRequests {
						t.Fatalf("attempted to write %d request facts before starting the workflow, want %d", len(graph.facts), wantRequests)
					}
					options := args[0].(ScreenTestOptions)
					if wantRequests != 0 {
						if !reflect.DeepEqual(savedRequest.Options, options) {
							t.Errorf("saved options = %+v, want launched options %+v", savedRequest.Options, options)
						}
						var published bool
						if err := pool.QueryRow(t.Context(), `
							SELECT fact_published_at IS NOT NULL FROM screentest_requests
							WHERE tenant_uuid = $1 AND request_id = $2
						`, requestTenant, requestID).Scan(&published); err != nil {
							t.Fatalf("load request publication state before workflow start: %v", err)
						}
						if wantPublished := tt.factErr == nil; published != wantPublished {
							t.Errorf("request published = %v, want %v", published, wantPublished)
						}
					}
					starts = append(starts, options)
					if tt.startErr != nil {
						return nil, tt.startErr
					}
					run := mocks.NewWorkflowRun(t)
					run.On("GetID").Return("screen-test-dispatch")
					run.On("GetRunID").Return("run-id")
					return run, nil
				},
			}
			module := &Module{
				logger:                 logger,
				config:                 &ModuleConfig{MaxParallelTests: 3, FactDrivenEnabled: !tt.factDrivenDisabled},
				Runtime:                runtime,
				mainStore:              mainStore,
				nodeRegistryProvider:   registry,
				pool:                   pool,
				kg:                     graph,
				tenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
			}
			request := map[string]any{
				"script_name":               script.Name,
				"entrypoint_name":           "dispatch",
				"node_selection":            NodeSelectionConfig{ExplicitNodes: []string{"node-a"}},
				"tags":                      []string{"dispatch-test"},
				"launch_args":               map[string]any{sharedresultstore.DispatchContractLaunchArg: "test-contract"},
				"custom_workflow_id_prefix": requestPrefix,
			}
			if tt.phases != nil {
				request["fixed_phase_configs"] = tt.phases
			}
			if tt.sieve != nil {
				request["sieve_config"] = tt.sieve
			}
			body, err := json.Marshal(request)
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			req := httptest.NewRequest(http.MethodPost, "/screen-test/start", bytes.NewReader(body)).WithContext(temporalutil.WithClient(ctx, temporalClient))
			rec := httptest.NewRecorder()
			module.handleScreenTestStart(rec, req)
			if len(graph.facts) != wantRequests {
				t.Errorf("request fact write attempts = %d, want %d", len(graph.facts), wantRequests)
			}
			var requestCount int
			if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM screentest_requests WHERE tenant_uuid = $1`, requestTenant).Scan(&requestCount); err != nil {
				t.Fatalf("count saved requests: %v", err)
			}
			if requestCount != wantRequests {
				t.Errorf("saved requests = %d, want %d", requestCount, wantRequests)
			}
			if tt.wantErr != "" {
				wantStatus, wantStarts := http.StatusBadRequest, 0
				if tt.startErr != nil {
					wantStatus, wantStarts = http.StatusInternalServerError, 1
				}
				if rec.Code != wantStatus || !strings.Contains(rec.Body.String(), tt.wantErr) {
					t.Errorf("response = (%d, %q), want %d with %q", rec.Code, rec.Body.String(), wantStatus, tt.wantErr)
				}
				if len(starts) != wantStarts {
					t.Errorf("workflow start attempts = %d, want %d", len(starts), wantStarts)
				}
				return
			}
			if rec.Code != http.StatusOK || len(starts) != 1 {
				t.Fatalf("response = (%d, %q), starts = %d; want 200 and one start", rec.Code, rec.Body.String(), len(starts))
			}
			if phases := starts[0].FixedPhaseConfigs; len(phases) != 1 || phases[0].PhaseType != fixedPhaseTypeSingle {
				t.Errorf("started phases = %+v, want one single grouping phase", phases)
			}
			var response map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode launch response: %v", err)
			}
			if response["workflow_id"] != "screen-test-dispatch" || response["run_id"] != "run-id" {
				t.Errorf("launch response = %v, want the confirmed Temporal IDs", response)
			}
		})
	}
}
