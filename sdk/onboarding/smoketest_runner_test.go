// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/smokescripts"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/smoketeststore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// fakeSmokeTest is the registry entry for both in-process and script
// fakes. The runner branches on the concrete InProcess/Script interface,
// so the fake satisfies whichever set its embedding test composes in. This
// keeps the test fake table-driven friendly.
type fakeSmokeTest struct {
	id          string
	moduleName  string
	displayName string

	inProcessResult modules.SmokeTestResult
	inProcessErr    error

	interpretResults []modules.SmokeTestResult // queued; consumed by InterpretResult in order
	interpretIdx     int
}

func (f *fakeSmokeTest) ID() string          { return f.id }
func (f *fakeSmokeTest) ModuleName() string  { return f.moduleName }
func (f *fakeSmokeTest) DisplayName() string { return f.displayName }
func (f *fakeSmokeTest) Description() string { return "fake test for runner unit tests" }

type fakeInProcessSmokeTest struct{ *fakeSmokeTest }

func (f *fakeInProcessSmokeTest) Run(_ context.Context, _ modules.SmokeTestContext, _ json.RawMessage) (modules.SmokeTestResult, error) {
	return f.inProcessResult, f.inProcessErr
}

// fakeScriptSmokeTest is the registry entry for ScriptSmokeTest fakes.
// scriptName/functionName feed the runner's dispatcher call; argsMap is
// returned verbatim from BuildArgs so tests can assert the runner forwards
// kwargs untouched.
type fakeScriptSmokeTest struct {
	*fakeSmokeTest

	scriptName   string
	functionName string
	argsMap      map[string]any
	buildArgsFn  func(json.RawMessage) (map[string]any, error)
	argsErr      error
}

func (f *fakeScriptSmokeTest) ScriptName() string   { return f.scriptName }
func (f *fakeScriptSmokeTest) FunctionName() string { return f.functionName }

func (f *fakeScriptSmokeTest) BuildArgs(_ modules.SmokeTestContext, inputs json.RawMessage) (map[string]any, error) {
	if f.buildArgsFn != nil {
		return f.buildArgsFn(inputs)
	}
	return f.argsMap, f.argsErr
}

func (f *fakeScriptSmokeTest) InterpretResult(_ any) modules.SmokeTestResult {
	if f.interpretIdx >= len(f.interpretResults) {
		return modules.SmokeTestResult{Status: modules.SmokeTestFailed, Message: "no more interpret results queued"}
	}
	res := f.interpretResults[f.interpretIdx]
	f.interpretIdx++
	return res
}

// fakeDispatcher records all ExecuteScript/GetResult calls and returns
// canned results in order, so tests can assert that the runner dispatched
// (or polled) the right workflow ID without standing up Temporal.
// Concurrent access is unlikely in HTTP handler tests but the mutex keeps
// it correct if a test ever loops.
type fakeDispatcher struct {
	mu sync.Mutex

	executeScripts  []executeScriptCall
	executeScriptFn func(scriptName, fnName, workflowID string, argsMap map[string]any) (SmokeTestWorkflowExecution, error)

	getResults []getResultCall
	resultFn   func(workflowID string, resultPtr any) (workflowErr, err error)
}

type executeScriptCall struct {
	ScriptName     string
	FunctionName   string
	WorkflowID     string
	ConfigID       int64
	ConfigSHA      string
	ResolvedTenant uuid.UUID
	ResolvedID     string
	ArgsMap        map[string]any
}

type getResultCall struct {
	WorkflowID   string
	FunctionName string
}

type fakeSmokeTemporalClient struct {
	client.Client

	workflowRun client.WorkflowRun
	queryValue  converter.EncodedValue
	queryErr    error
	getID       string
	queryID     string
	queryCalls  int
}

func (c *fakeSmokeTemporalClient) GetWorkflow(_ context.Context, workflowID, _ string) client.WorkflowRun {
	c.getID = workflowID
	return c.workflowRun
}

func (c *fakeSmokeTemporalClient) QueryWorkflow(_ context.Context, workflowID, _, _ string, _ ...interface{}) (converter.EncodedValue, error) {
	c.queryID = workflowID
	c.queryCalls++
	return c.queryValue, c.queryErr
}

type fakeSmokeWorkflowRun struct {
	client.WorkflowRun
	err error
}

func (r *fakeSmokeWorkflowRun) Get(_ context.Context, _ interface{}) error {
	return r.err
}

type fakeSmokeEncodedValue struct {
	raw json.RawMessage
	err error
}

func (v *fakeSmokeEncodedValue) HasValue() bool { return true }

func (v *fakeSmokeEncodedValue) Get(valuePtr interface{}) error {
	if v.err != nil {
		return v.err
	}
	raw, ok := valuePtr.(*json.RawMessage)
	if !ok {
		return fmt.Errorf("result pointer has type %T, want *json.RawMessage", valuePtr)
	}
	*raw = append((*raw)[:0], v.raw...)
	return nil
}

// TestSmokeTestWorkflowRequest_PinsEmbeddedScript guards the dispatcher's
// embed pinning: the request must carry the deterministic embedded script ID
// (so the worker loads by ID and bypasses blue-green selection) and skip
// indexing. The end-to-end test can't catch a pinning regression on its own —
// the overlay also serves by name, so a fallback to name lookup would still
// succeed — so this asserts the pin directly.
func TestSmokeTestWorkflowRequest_PinsEmbeddedScript(t *testing.T) {
	configRef := tenant.ConfigRef{ConfigID: 7, ConfigSHA: "sha-7"}
	req := smokeTestWorkflowRequest("task-q", "smoketest.star", "smoke", "wf-1", configRef, map[string]any{"k": "v"})

	if req.ScriptID == nil || *req.ScriptID != smokescripts.ID("smoketest.star") {
		t.Errorf("ScriptID = %v, want pinned embedded ID %s", req.ScriptID, smokescripts.ID("smoketest.star"))
	}

	var opts core.ExecuteWorkflowOptions
	for _, o := range req.Options {
		o(&opts)
	}
	if !opts.SkipIndexing {
		t.Error("WithSkipIndexing not set; smoke runs must skip the script-run index")
	}
	if opts.WorkflowIDReusePolicy != enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE {
		t.Errorf("WorkflowIDReusePolicy = %v, want REJECT_DUPLICATE", opts.WorkflowIDReusePolicy)
	}
	if opts.WorkflowIDConflictPolicy != enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING {
		t.Errorf("WorkflowIDConflictPolicy = %v, want USE_EXISTING", opts.WorkflowIDConflictPolicy)
	}
	if req.ConfigRef != configRef {
		t.Errorf("ConfigRef = %+v, want %+v", req.ConfigRef, configRef)
	}
	if req.ScriptName != "smoketest.star" || req.WorkflowName != "smoke" || req.WorkflowID != "wf-1" || req.TaskQueue != "task-q" {
		t.Errorf("request fields not threaded: %+v", req)
	}
}

func (d *fakeDispatcher) ExecuteScript(ctx context.Context, scriptName, fnName, workflowID string, configRef tenant.ConfigRef, argsMap map[string]any) (SmokeTestWorkflowExecution, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	resolvedTenant := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	d.executeScripts = append(d.executeScripts, executeScriptCall{
		ScriptName:     scriptName,
		FunctionName:   fnName,
		WorkflowID:     workflowID,
		ConfigID:       configRef.ConfigID,
		ConfigSHA:      configRef.ConfigSHA,
		ResolvedTenant: tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID),
		ResolvedID:     resolvedTenant.TenantID,
		ArgsMap:        argsMap,
	})
	if d.executeScriptFn != nil {
		return d.executeScriptFn(scriptName, fnName, workflowID, argsMap)
	}
	return SmokeTestWorkflowExecution{WorkflowID: workflowID, RunID: "run-" + workflowID}, nil
}

func (d *fakeDispatcher) GetResult(_ context.Context, workflowID, fnName string, resultPtr any) (error, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.getResults = append(d.getResults, getResultCall{WorkflowID: workflowID, FunctionName: fnName})
	if d.resultFn != nil {
		return d.resultFn(workflowID, resultPtr)
	}
	return nil, nil
}

// newSmokeTestServerHarness wires a real PgxTenantStore + real
// PgxSmokeTestStore + a fakeDispatcher so each test can exercise the same
// production code path that PR 4 already covers, only with the smoke-test
// side stubbed where Temporal would otherwise live.
type smokeTestServerHarness struct {
	srv        *Server
	store      tenantstore.TenantStore
	smokeStore smoketeststore.SmokeTestStore
	dispatcher *fakeDispatcher
}

type failUpsertSmokeStore struct {
	smoketeststore.SmokeTestStore

	mu         sync.Mutex
	callCount  int
	failOnCall int
}

func (s *failUpsertSmokeStore) Upsert(ctx context.Context, row smoketeststore.SmokeTestRow) error {
	s.mu.Lock()
	s.callCount++
	call := s.callCount
	s.mu.Unlock()
	if call == s.failOnCall {
		return errors.New("injected smoke test upsert failure")
	}
	return s.SmokeTestStore.Upsert(ctx, row)
}

func newSmokeTestServerHarness(t *testing.T) *smokeTestServerHarness {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	store := tenantstore.NewPgxTenantStore(pool)
	smokeStore := smoketeststore.NewPGX(pool)
	dispatcher := &fakeDispatcher{}
	srv := NewServer(slogt.New(t), store, WithSmokeTestStore(smokeStore), WithSmokeTestDispatcher(dispatcher))
	return &smokeTestServerHarness{
		srv:        srv,
		store:      store,
		smokeStore: smokeStore,
		dispatcher: dispatcher,
	}
}

// registerFakeSmokeTest registers the given fake against the global
// modules registry and arranges for it to be re-registered on each call.
// We don't unregister: re-registering with the same ID is idempotent per
// RegisterSmokeTest semantics. Tests should use unique IDs to avoid bleed
// across cases.
func registerFakeSmokeTest(t *testing.T, test modules.SmokeTest) {
	t.Helper()
	modules.RegisterSmokeTest(test)
}

// registerFakeFormModule gives a fake module the form every checkable module
// has, since a resume restores check results only into form cards. Like
// registerFakeSmokeTest it never unregisters, so use unique module names.
func registerFakeFormModule(t *testing.T, moduleName string) {
	t.Helper()
	modules.RegisterModuleDescriptor(moduleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c fakeFormConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{DisplayName: moduleName},
	})
}

type fakeFormConfig struct {
	Placeholder bool `toml:"placeholder" json:"placeholder"`
}

func (fakeFormConfig) Validate() error { return nil }

// makeTOMLForModule builds a minimal cumulative TOML containing exactly
// one module under the namespaced [modules.<name>] shape that the loader
// recognizes. Smoke-test eligibility comes from parsing this TOML, so the
// shape (and at least one key inside the module table) matters.
func makeTOMLForModule(moduleName string) string {
	return fmt.Sprintf("temporal_ui_base_url = \"https://temporal.example/namespaces/default/\"\n\n[modules.%s]\nplaceholder = true\n", moduleName)
}

func TestEligibleSmokeTestsDoesNotResolveExternalPlaceholders(t *testing.T) {
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id:         "secretmeta.fake",
		moduleName: "secretmeta",
	}})

	eligible, err := eligibleSmokeTests(`
[modules.secretmeta]
cert_file = "{jsonfile_as_file:/missing/secret.json:cert.pem}"
`)
	if err != nil {
		t.Fatalf("eligibleSmokeTests() error = %v", err)
	}
	if len(eligible) != 1 {
		t.Fatalf("eligibleSmokeTests() returned %d tests, want 1", len(eligible))
	}
	if eligible[0].ID() != "secretmeta.fake" {
		t.Fatalf("eligibleSmokeTests()[0].ID() = %q, want secretmeta.fake", eligible[0].ID())
	}
}

// createConfiguringTenantForSmoke creates a configuring tenant + one
// /config/step row so smoke-test tests have a real (tenant_uuid,
// config_id) tuple to target. Returns both ids.
func createConfiguringTenantForSmoke(t *testing.T, h *smokeTestServerHarness, moduleName string) (uuid.UUID, int64) {
	t.Helper()
	tenant, err := h.store.Create(t.Context(), &tenantstore.Tenant{
		ID:          ptrStr("smoke-tenant-" + moduleName),
		DisplayName: ptrStr("Smoke Tenant"),
		ClusterType: ptrStr("ssh"),
		Status:      tenantstore.TenantStatusConfiguring,
		CreatedBy:   ptrStr("ops@example.com"),
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	cfg, err := h.store.CreateConfig(t.Context(), tenant.UUID, makeTOMLForModule(moduleName), "ops@example.com", nil)
	if err != nil {
		t.Fatalf("create config: %v", err)
	}
	return tenant.UUID, cfg.ID
}

func ptrStr(s string) *string { return &s }

// postSmokeRun / postSmokePoll / getSmokeList are thin wrappers around
// postJSON that decode the smoke-specific response shapes. Route
// dispatch lives in dispatchToHandler (server_test.go) so wizard and
// smoke routes share one router shim.
func postSmokeRun(t *testing.T, srv *Server, tenantUUID uuid.UUID, configID int64, body any) *smokeRunRecorded {
	t.Helper()
	path := fmt.Sprintf("/api/v1/tenant/%s/config/%d/smoketest/run", tenantUUID, configID)
	rec := postJSON(t, srv, http.MethodPost, path, body)
	out := &smokeRunRecorded{Code: rec.Code, Body: rec.Body.String()}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(out.Body), &out.Resp); err != nil {
			t.Fatalf("decode run response %q: %v", out.Body, err)
		}
	}
	return out
}

func postSmokeSkip(t *testing.T, srv *Server, tenantUUID uuid.UUID, configID int64, body any) *smokeRunRecorded {
	t.Helper()
	path := fmt.Sprintf("/api/v1/tenant/%s/config/%d/smoketest/skip", tenantUUID, configID)
	rec := postJSON(t, srv, http.MethodPost, path, body)
	out := &smokeRunRecorded{Code: rec.Code, Body: rec.Body.String()}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(out.Body), &out.Resp); err != nil {
			t.Fatalf("decode skip response %q: %v", out.Body, err)
		}
	}
	return out
}

func postSmokePoll(t *testing.T, srv *Server, tenantUUID uuid.UUID, configID int64, smokeTestID string) *smokePollRecorded {
	t.Helper()
	path := fmt.Sprintf("/api/v1/tenant/%s/config/%d/smoketest/%s/poll", tenantUUID, configID, smokeTestID)
	rec := postJSON(t, srv, http.MethodPost, path, nil)
	out := &smokePollRecorded{Code: rec.Code, Body: rec.Body.String()}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(out.Body), &out.Resp); err != nil {
			t.Fatalf("decode poll response %q: %v", out.Body, err)
		}
	}
	return out
}

func getSmokeList(t *testing.T, srv *Server, tenantUUID uuid.UUID, configID int64) *smokeListRecorded {
	t.Helper()
	path := fmt.Sprintf("/api/v1/tenant/%s/config/%d/smoketest", tenantUUID, configID)
	rec := postJSON(t, srv, http.MethodGet, path, nil)
	out := &smokeListRecorded{Code: rec.Code, Body: rec.Body.String()}
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal([]byte(out.Body), &out.Resp); err != nil {
			t.Fatalf("decode list response %q: %v", out.Body, err)
		}
	}
	return out
}

type smokeRunRecorded struct {
	Code int
	Body string
	Resp smokeTestRunResponse
}
type smokePollRecorded struct {
	Code int
	Body string
	Resp smokeTestPollResponse
}
type smokeListRecorded struct {
	Code int
	Body string
	Resp smokeTestListResponse
}

// TestSmokeRun_InProcess_Pass_AggregatesToValidated covers the happy path
// for an in-process smoke test: the runner runs the test inline, persists
// a passed row, and the aggregate flips to 'validated'. Activation is
// deferred to /finalize, so the tenant's ActiveConfigID must stay unset.
func TestSmokeRun_InProcess_Pass_AggregatesToValidated(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "ipfake.pass", moduleName: "ipfake_pass", displayName: "IP Fake Pass",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed, Message: "ok"},
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "ipfake_pass")

	got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "ipfake_pass"})
	if got.Code != http.StatusOK {
		t.Fatalf("got %d: %s", got.Code, got.Body)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationValidated) {
		t.Errorf("ConfigValidationStatus = %q, want validated", got.Resp.ConfigValidationStatus)
	}
	if len(got.Resp.Results) != 1 || got.Resp.Results[0].Status != string(modules.SmokeTestPassed) {
		t.Errorf("results = %+v, want one passed row", got.Resp.Results)
	}

	tenant, err := h.store.GetByUUID(t.Context(), tenantUUID)
	if err != nil {
		t.Fatalf("reload tenant: %v", err)
	}
	if tenant.ActiveConfigID != nil {
		t.Errorf("ActiveConfigID = %v, want nil (runner must not auto-activate; /finalize owns activation)", *tenant.ActiveConfigID)
	}
}

// TestSmokeRun_ThenFinalize_ActivatesConfig pins down the wizard's full
// happy path end-to-end across the runner/finalize seam. The runner and
// /finalize each own one half of activation now — the runner stops at
// validation_status='validated' with ActiveConfigID nil, and /finalize
// is the only thing that flips the tenant active and sets
// ActiveConfigID. Splitting the two means this seam is the only place
// where a regression on either side (runner re-adds activation, or
// /finalize stops accepting validated configs that lack an active
// pointer) can be caught.
func TestSmokeRun_ThenFinalize_ActivatesConfig(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "e2efake.pass", moduleName: "e2efake", displayName: "E2E Fake",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed, Message: "ok"},
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "e2efake")

	runResp := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "e2efake"})
	if runResp.Code != http.StatusOK {
		t.Fatalf("smoketest/run got %d: %s", runResp.Code, runResp.Body)
	}
	if runResp.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationValidated) {
		t.Fatalf("ConfigValidationStatus after run = %q, want validated", runResp.Resp.ConfigValidationStatus)
	}
	preFinalize, err := h.store.GetByUUID(t.Context(), tenantUUID)
	if err != nil {
		t.Fatalf("reload tenant pre-finalize: %v", err)
	}
	if preFinalize.ActiveConfigID != nil {
		t.Fatalf("ActiveConfigID before finalize = %v, want nil (runner must not activate)", *preFinalize.ActiveConfigID)
	}

	finalizeRec := postJSON(t, h.srv, http.MethodPost, "/api/v1/tenant/"+tenantUUID.String()+"/finalize", map[string]any{})
	if finalizeRec.Code != http.StatusOK {
		t.Fatalf("finalize got %d: %s", finalizeRec.Code, finalizeRec.Body.String())
	}
	var finalizeResp finalizeTenantResponse
	if decErr := json.NewDecoder(finalizeRec.Body).Decode(&finalizeResp); decErr != nil {
		t.Fatalf("decode finalize response: %v", decErr)
	}
	if finalizeResp.ConfigID != configID {
		t.Errorf("finalize config_id = %d, want %d", finalizeResp.ConfigID, configID)
	}
	if finalizeResp.Status != string(tenantstore.TenantStatusRegistered) {
		t.Errorf("finalize status surface = %q, want %q", finalizeResp.Status, tenantstore.TenantStatusRegistered)
	}

	postFinalize, err := h.store.GetByUUID(t.Context(), tenantUUID)
	if err != nil {
		t.Fatalf("reload tenant post-finalize: %v", err)
	}
	if postFinalize.Status != tenantstore.TenantStatusActive {
		t.Errorf("tenant status after finalize = %q, want %q", postFinalize.Status, tenantstore.TenantStatusActive)
	}
	if postFinalize.ActiveConfigID == nil || *postFinalize.ActiveConfigID != configID {
		t.Errorf("ActiveConfigID after finalize = %v, want %d", postFinalize.ActiveConfigID, configID)
	}
}

// TestSmokeRun_InProcess_Fail_AggregatesToFailed verifies that a failed
// in-process result drives the aggregate to 'failed' and leaves the
// tenant's ActiveConfigID untouched. The runner never activates configs
// (that's /finalize's job), so a failed config trivially can't be
// activated here either.
func TestSmokeRun_InProcess_Fail_AggregatesToFailed(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "ipfake.fail", moduleName: "ipfake_fail", displayName: "IP Fake Fail",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestFailed, Message: "boom"},
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "ipfake_fail")

	got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "ipfake_fail"})
	if got.Code != http.StatusOK {
		t.Fatalf("got %d: %s", got.Code, got.Body)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationFailed) {
		t.Errorf("ConfigValidationStatus = %q, want failed", got.Resp.ConfigValidationStatus)
	}
	tenant, err := h.store.GetByUUID(t.Context(), tenantUUID)
	if err != nil {
		t.Fatalf("reload tenant: %v", err)
	}
	if tenant.ActiveConfigID != nil {
		t.Errorf("ActiveConfigID = %v, want nil (runner must not activate; /finalize owns activation)", *tenant.ActiveConfigID)
	}
}

func TestSmokeSkip_ValidatesConfigWithoutRunningChecks(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	check := &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "skipfake.check", moduleName: "skipfake", displayName: "Skip Fake Check",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestFailed, Message: "must not run"},
	}}
	registerFakeSmokeTest(t, check)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "skipfake")

	got := postSmokeSkip(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "skipfake"})
	if got.Code != http.StatusOK {
		t.Fatalf("got %d: %s", got.Code, got.Body)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationValidated) {
		t.Errorf("ConfigValidationStatus = %q, want validated", got.Resp.ConfigValidationStatus)
	}
	if len(got.Resp.Results) != 1 || got.Resp.Results[0].Status != string(modules.SmokeTestSkipped) {
		t.Errorf("results = %+v, want one skipped row", got.Resp.Results)
	}
	row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, check.ID())
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != string(modules.SmokeTestSkipped) {
		t.Errorf("row.Status = %q, want skipped", row.Status)
	}
}

// TestSmokeRun_Workflow_DispatchesAndPersistsPending verifies the workflow
// branch: the runner calls BuildArgs, dispatches via the dispatcher, and
// writes a pending row. The aggregate stays 'pending' because the
// workflow has not produced a terminal result yet.
// TestSmokePoll_TerminalRow_ShortCircuits guarantees that a /poll against
// an already-terminal row does NOT call the dispatcher again. Re-polling
// is a wizard-side affordance that must stay cheap.
func TestSmokePoll_TerminalRow_ShortCircuits(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.shortcircuit", moduleName: "scriptfake_short", displayName: "Script Fake Short",
			interpretResults: []modules.SmokeTestResult{
				{Status: modules.SmokeTestPassed, Message: "done"},
			},
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, sc)

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_short")

	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_short"}); got.Code != http.StatusOK {
		t.Fatalf("run got %d: %s", got.Code, got.Body)
	}
	if got := postSmokePoll(t, h.srv, tenantUUID, configID, "scriptfake.shortcircuit"); got.Code != http.StatusOK {
		t.Fatalf("first poll got %d: %s", got.Code, got.Body)
	}
	// Re-poll: must NOT invoke the dispatcher again.
	if got := postSmokePoll(t, h.srv, tenantUUID, configID, "scriptfake.shortcircuit"); got.Code != http.StatusOK {
		t.Fatalf("second poll got %d: %s", got.Code, got.Body)
	}
	if len(h.dispatcher.getResults) != 1 {
		t.Errorf("dispatcher.GetResult called %d times after second poll, want 1 (terminal short-circuit)", len(h.dispatcher.getResults))
	}
}

// TestSmokeList_SynthesizesNeverRunForMissing verifies that the list
// endpoint emits a synthetic neverRunStatus entry for every eligible test
// that has no persisted row yet.
func TestSmokeList_SynthesizesNeverRunForMissing(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "listfake.ran", moduleName: "listmod", displayName: "List Ran",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed, Message: "ok"},
	}})
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "listfake.unran", moduleName: "listmod", displayName: "List Unran",
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "listmod")

	// Run only the first test by writing the row directly through the
	// store so the runner doesn't pull both tests in at once.
	if err := h.smokeStore.Upsert(t.Context(), smoketeststore.SmokeTestRow{
		TenantUUID: tenantUUID, ConfigID: configID, WorkflowID: "listfake.ran", ModuleName: "listmod",
		Status: string(modules.SmokeTestPassed), Message: "ok",
	}); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	got := getSmokeList(t, h.srv, tenantUUID, configID)
	if got.Code != http.StatusOK {
		t.Fatalf("list got %d: %s", got.Code, got.Body)
	}
	byID := map[string]smokeTestResultDTO{}
	for _, r := range got.Resp.Results {
		byID[r.SmokeTestID] = r
	}
	if r, ok := byID["listfake.ran"]; !ok || r.Status != string(modules.SmokeTestPassed) {
		t.Errorf("listfake.ran = %+v, want passed", r)
	}
	if r, ok := byID["listfake.unran"]; !ok || r.Status != neverRunStatus {
		t.Errorf("listfake.unran = %+v, want never_run", r)
	}
}

// TestSmokeRun_BadRequest covers the input surface for /smoketest/run.
func TestSmokeRun_BadRequest(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "ssh")

	t.Run("missing module_name", func(t *testing.T) {
		got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{})
		if got.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400 (body=%s)", got.Code, got.Body)
		}
	})

	t.Run("unknown tenant", func(t *testing.T) {
		got := postSmokeRun(t, h.srv, uuid.New(), configID, map[string]any{"module_name": "ssh"})
		if got.Code != http.StatusNotFound {
			t.Errorf("got %d, want 404 (body=%s)", got.Code, got.Body)
		}
	})

	t.Run("unknown config_id", func(t *testing.T) {
		got := postSmokeRun(t, h.srv, tenantUUID, configID+999, map[string]any{"module_name": "ssh"})
		if got.Code != http.StatusNotFound {
			t.Errorf("got %d, want 404 (body=%s)", got.Code, got.Body)
		}
	})

	t.Run("non-numeric config id", func(t *testing.T) {
		path := fmt.Sprintf("/api/v1/tenant/%s/config/not-a-number/smoketest/run", tenantUUID)
		rec := postJSON(t, h.srv, http.MethodPost, path, map[string]any{"module_name": "ssh"})
		if rec.Code != http.StatusBadRequest {
			t.Errorf("got %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
	})
}

// TestSmokeRun_BuildArgs_ErrorRouting verifies that ErrInputRequired from
// BuildArgs surfaces as 422 (user-fixable) while other errors surface as 500
// (infra fault), so a corrupt config_toml row isn't masked as a client error.
func TestSmokeRun_BuildArgs_ErrorRouting(t *testing.T) {
	t.Run("ErrInputRequired maps to 422", func(t *testing.T) {
		h := newSmokeTestServerHarness(t)
		sc := &fakeScriptSmokeTest{
			fakeSmokeTest: &fakeSmokeTest{id: "argsroute.input", moduleName: "argsroute", displayName: "Args Route Input"},
			argsErr:       fmt.Errorf("%w: hostname not set", modules.ErrInputRequired),
		}
		registerFakeSmokeTest(t, sc)
		tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "argsroute")
		got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "argsroute"})
		if got.Code != http.StatusUnprocessableEntity {
			t.Errorf("got %d, want 422 (body=%s)", got.Code, got.Body)
		}
	})

	t.Run("infra error maps to 500", func(t *testing.T) {
		h := newSmokeTestServerHarness(t)
		sc := &fakeScriptSmokeTest{
			fakeSmokeTest: &fakeSmokeTest{id: "argsroute.infra", moduleName: "argsroute2", displayName: "Args Route Infra"},
			argsErr:       errors.New("parse tenant config TOML: unexpected key"),
		}
		registerFakeSmokeTest(t, sc)
		tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "argsroute2")
		got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "argsroute2"})
		if got.Code != http.StatusInternalServerError {
			t.Errorf("got %d, want 500 (body=%s)", got.Code, got.Body)
		}
	})
}

// TestSmokePoll_InProcessTest_400 verifies that polling a registered
// in-process test is refused — there's nothing to poll for those.
func TestSmokePoll_InProcessTest_400(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "polldenied.fake", moduleName: "polldenied", displayName: "Poll Denied",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed},
	}})
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "polldenied")
	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "polldenied"}); got.Code != http.StatusOK {
		t.Fatalf("seed run got %d: %s", got.Code, got.Body)
	}

	got := postSmokePoll(t, h.srv, tenantUUID, configID, "polldenied.fake")
	if got.Code != http.StatusBadRequest {
		t.Errorf("got %d, want 400 (body=%s)", got.Code, got.Body)
	}
}

// TestSmokePoll_UnknownSmokeTest_400 verifies that polling a smoke test
// id that isn't registered fails fast with 400.
func TestSmokePoll_UnknownSmokeTest_400(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "ssh")
	got := postSmokePoll(t, h.srv, tenantUUID, configID, "no.such.test")
	if got.Code != http.StatusBadRequest {
		t.Errorf("got %d, want 400 (body=%s)", got.Code, got.Body)
	}
}

// TestSmokePoll_NotDispatched_409 covers the case where the wizard polls
// before running: nothing to fetch yet, surface a 409 so the client can
// distinguish "race with a re-run" from "user clicked Refresh manually".
func TestSmokePoll_NotDispatched_409(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "pollwait.fake", moduleName: "pollwait", displayName: "Poll Wait",
		},
		scriptName:   "pollwait.star",
		functionName: "smoke",
	}
	registerFakeSmokeTest(t, sc)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "pollwait")

	got := postSmokePoll(t, h.srv, tenantUUID, configID, "pollwait.fake")
	if got.Code != http.StatusConflict {
		t.Errorf("got %d, want 409 (body=%s)", got.Code, got.Body)
	}
}

// TestRecomputeConfigStatus_PendingWhenAnyMissing covers the aggregation
// rule for a partially-evaluated module: if any eligible test has no row,
// validation_status stays 'pending' even when the present rows all pass.
func TestRecomputeConfigStatus_PendingWhenAnyMissing(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "agg.a", moduleName: "aggmod", displayName: "Agg A",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed},
	}})
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "agg.b", moduleName: "aggmod", displayName: "Agg B",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed},
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "aggmod")

	// Seed only one of the two eligible tests directly.
	if err := h.smokeStore.Upsert(t.Context(), smoketeststore.SmokeTestRow{
		TenantUUID: tenantUUID, ConfigID: configID, WorkflowID: "agg.a", ModuleName: "aggmod",
		Status: string(modules.SmokeTestPassed), Message: "ok",
	}); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	status, err := h.srv.recomputeConfigStatus(t.Context(), tenantUUID, configID)
	if err != nil {
		t.Fatalf("recompute: %v", err)
	}
	if status != tenantstore.ConfigValidationPending {
		t.Errorf("status = %q, want pending (one eligible test still missing)", status)
	}
}

// TestRecomputeConfigStatus_ValidatedDoesNotActivateConfig pins down the
// boundary between the runner and /finalize: recomputeConfigStatus must
// flip validation_status to 'validated' when all eligible tests pass,
// but it must NOT call SetActiveConfig. Activation is owned by
// /finalize so the user has to explicitly commit the config.
func TestRecomputeConfigStatus_ValidatedDoesNotActivateConfig(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	registerFakeSmokeTest(t, &fakeInProcessSmokeTest{&fakeSmokeTest{
		id: "agg.solo", moduleName: "aggsolo", displayName: "Agg Solo",
		inProcessResult: modules.SmokeTestResult{Status: modules.SmokeTestPassed},
	}})

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "aggsolo")
	if err := h.smokeStore.Upsert(t.Context(), smoketeststore.SmokeTestRow{
		TenantUUID: tenantUUID, ConfigID: configID, WorkflowID: "agg.solo", ModuleName: "aggsolo",
		Status: string(modules.SmokeTestPassed), Message: "ok",
	}); err != nil {
		t.Fatalf("seed row: %v", err)
	}

	status, err := h.srv.recomputeConfigStatus(t.Context(), tenantUUID, configID)
	if err != nil {
		t.Fatalf("recompute: %v", err)
	}
	if status != tenantstore.ConfigValidationValidated {
		t.Fatalf("status = %q, want validated", status)
	}
	tenant, err := h.store.GetByUUID(t.Context(), tenantUUID)
	if err != nil {
		t.Fatalf("reload tenant: %v", err)
	}
	if tenant.ActiveConfigID != nil {
		t.Errorf("ActiveConfigID = %v, want nil (runner must not activate; /finalize owns activation)", *tenant.ActiveConfigID)
	}
}

// TestSmokeTestWorkflowID_Stable nails down the workflow id format so a
// careless rename doesn't silently break the /poll handler's ability to
// re-derive the id from path params.
func TestSmokeTestWorkflowID_Stable(t *testing.T) {
	if got := smokeTestWorkflowID(42, "ssh.connectivity", 0); got != "smoke_42_ssh.connectivity" {
		t.Errorf("legacy smokeTestWorkflowID = %q, want smoke_42_ssh.connectivity", got)
	}
	if got := smokeTestWorkflowID(42, "ssh.connectivity", 2); got != "smoke_42_ssh.connectivity_2" {
		t.Errorf("attempt smokeTestWorkflowID = %q, want smoke_42_ssh.connectivity_2", got)
	}
}

func TestTemporalSmokeTestDispatcher_GetResultErrorRouting(t *testing.T) {
	terminalErr := fmt.Errorf("workflow failed: %w", &temporal.WorkflowExecutionError{})
	testCases := []struct {
		name            string
		workflowGetErr  error
		queryErr        error
		queryDecodeErr  error
		wantWorkflowErr error
		wantPollErr     bool
		wantQueryCalls  int
		wantRaw         string
	}{
		{
			name:            "terminal workflow execution failure",
			workflowGetErr:  terminalErr,
			wantWorkflowErr: terminalErr,
		},
		{
			name:           "workflow transport failure",
			workflowGetErr: errors.New("temporal service unavailable"),
			wantPollErr:    true,
		},
		{
			name:           "query failure",
			queryErr:       errors.New("query service unavailable"),
			wantPollErr:    true,
			wantQueryCalls: 1,
		},
		{
			name:           "query decode failure",
			queryDecodeErr: errors.New("payload decode failed"),
			wantPollErr:    true,
			wantQueryCalls: 1,
		},
		{
			name:           "successful query",
			wantQueryCalls: 1,
			wantRaw:        `{"passed":true}`,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			encoded := &fakeSmokeEncodedValue{
				raw: json.RawMessage(`{"passed":true}`),
				err: testCase.queryDecodeErr,
			}
			temporalClient := &fakeSmokeTemporalClient{
				workflowRun: &fakeSmokeWorkflowRun{err: testCase.workflowGetErr},
				queryValue:  encoded,
				queryErr:    testCase.queryErr,
			}
			tenantUUID := uuid.New()
			ctx := temporalutil.WithClient(t.Context(), temporalClient)
			ctx = smokeTestDispatchContext(ctx, tenantUUID, "smoke-tenant")
			dispatcher := NewTemporalSmokeTestDispatcher("test-queue", &core.Maestro{
				TenantWorkflowExecutor: workflowexec.NewTenantExecutor(workflowexec.ModeMulti),
			})
			var raw json.RawMessage

			workflowErr, pollErr := dispatcher.GetResult(ctx, "workflow-id", "smoke", &raw)
			if workflowErr != testCase.wantWorkflowErr {
				t.Errorf("workflowErr = %v, want %v", workflowErr, testCase.wantWorkflowErr)
			}
			if (pollErr != nil) != testCase.wantPollErr {
				t.Errorf("pollErr = %v, wantPollErr %t", pollErr, testCase.wantPollErr)
			}
			if temporalClient.queryCalls != testCase.wantQueryCalls {
				t.Errorf("QueryWorkflow calls = %d, want %d", temporalClient.queryCalls, testCase.wantQueryCalls)
			}
			wantWorkflowID := fmt.Sprintf("smoke-tenant:%s:workflow-id", tenantUUID)
			if temporalClient.getID != wantWorkflowID {
				t.Errorf("GetWorkflow ID = %q, want %q", temporalClient.getID, wantWorkflowID)
			}
			if testCase.wantQueryCalls > 0 && temporalClient.queryID != wantWorkflowID {
				t.Errorf("QueryWorkflow ID = %q, want %q", temporalClient.queryID, wantWorkflowID)
			}
			if string(raw) != testCase.wantRaw {
				t.Errorf("raw = %q, want %q", raw, testCase.wantRaw)
			}
		})
	}
}

// TestDispatcher_RequiresTemporalClient sanity-checks the production
// dispatcher's behavior when its dependencies are missing. We expect an
// error rather than a nil dereference: GetResult needs the Temporal
// client in the request context, ExecuteScript needs a *core.Maestro on
// the dispatcher itself.
func TestDispatcher_RequiresTemporalClient(t *testing.T) {
	d := NewTemporalSmokeTestDispatcher("any-queue", nil)
	if _, err := d.GetResult(context.Background(), "id", "smoke", nil); err == nil {
		t.Error("GetResult without client: got nil error, want non-nil")
	}
	if _, err := d.ExecuteScript(context.Background(), "x.star", "fn", "id", tenant.ConfigRef{ConfigID: 1}, nil); err == nil {
		t.Error("ExecuteScript without core.Maestro: got nil error, want non-nil")
	}
}

// TestSmokeRun_Script_DispatchesAndPersistsPending mirrors the workflow
// variant but covers the ScriptSmokeTest branch: the runner must call
// dispatcher.ExecuteScript with (scriptName, fnName, workflowID, argsMap),
// persist a pending row, and aggregate to validation_status=pending.
func TestSmokeRun_Script_DispatchesAndPersistsPending(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.test", moduleName: "scriptfake", displayName: "Script Fake",
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{"hostname": "node-1"},
	}
	registerFakeSmokeTest(t, sc)

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake")
	h.dispatcher.executeScriptFn = func(_, _, workflowID string, _ map[string]any) (SmokeTestWorkflowExecution, error) {
		return SmokeTestWorkflowExecution{
			WorkflowID: fmt.Sprintf("smoke-tenant-scriptfake:%s:%s", tenantUUID, workflowID),
			RunID:      "run-" + workflowID,
		}, nil
	}

	got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake"})
	if got.Code != http.StatusOK {
		t.Fatalf("got %d: %s", got.Code, got.Body)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationPending) {
		t.Errorf("ConfigValidationStatus = %q, want pending", got.Resp.ConfigValidationStatus)
	}
	if len(h.dispatcher.executeScripts) != 1 {
		t.Fatalf("dispatcher.ExecuteScript called %d times, want 1", len(h.dispatcher.executeScripts))
	}
	call := h.dispatcher.executeScripts[0]
	wantWorkflowID := smokeTestWorkflowID(configID, "scriptfake.test", 1)
	// The runner addresses the script by its module-scoped name so the pinned
	// ID matches the smokescripts overlay entry for this module.
	wantScript := smokescripts.ScopedName("scriptfake", "scriptfake.star")
	if call.ScriptName != wantScript || call.FunctionName != "smoke" || call.WorkflowID != wantWorkflowID {
		t.Errorf("ExecuteScript call = %+v, want scriptName=%s fnName=smoke workflowID=%s", call, wantScript, wantWorkflowID)
	}
	if call.ConfigID != configID {
		t.Errorf("ExecuteScript ConfigID = %d, want %d (draft config under validation must be pinned)", call.ConfigID, configID)
	}
	if call.ConfigSHA == "" {
		t.Error("ExecuteScript ConfigSHA is empty; the pin must carry the SHA so an edited draft fails the worker fetch")
	}
	if call.ResolvedTenant != tenantUUID {
		t.Errorf("ExecuteScript dispatch tenant = %s, want %s (must run as the config owner, not the ambient request tenant)", call.ResolvedTenant, tenantUUID)
	}
	if call.ResolvedID != "smoke-tenant-scriptfake" {
		t.Errorf("ExecuteScript dispatch tenant ID = %q, want %q", call.ResolvedID, "smoke-tenant-scriptfake")
	}
	if call.ArgsMap["hostname"] != "node-1" {
		t.Errorf("ArgsMap[hostname] = %v, want node-1", call.ArgsMap["hostname"])
	}
	row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, "scriptfake.test")
	if err != nil {
		t.Fatalf("Get persisted row: %v", err)
	}
	if row.Status != string(modules.SmokeTestPending) {
		t.Errorf("row.Status = %q, want pending", row.Status)
	}
	if row.RunID == nil || *row.RunID != "run-"+wantWorkflowID {
		t.Errorf("row.RunID = %v, want run-%s", row.RunID, wantWorkflowID)
	}
	escapedPhysicalWorkflowID := "smoke-tenant-scriptfake%3A" + tenantUUID.String() + "%3A" + wantWorkflowID
	wantEvidenceURL := "https://temporal.example/namespaces/default/workflows/" + escapedPhysicalWorkflowID + "/run-" + wantWorkflowID + "/history"
	if row.EvidenceURL == nil || *row.EvidenceURL != wantEvidenceURL {
		t.Errorf("row.EvidenceURL = %v, want %q", row.EvidenceURL, wantEvidenceURL)
	}
	if got.Resp.Results[0].EvidenceURL != wantEvidenceURL {
		t.Errorf("response EvidenceURL = %q, want %q", got.Resp.Results[0].EvidenceURL, wantEvidenceURL)
	}
}

func TestSmokeTestDispatchContext_SelectsConfigOwner(t *testing.T) {
	tenantUUID := uuid.New()
	ambient := identity.ForUser("operator@example.com", "request-1").WithTenant(identity.TenantIdentity{
		TenantUUID: tenant.DefaultTenantUUID.String(),
		TenantID:   tenant.DefaultTenantID,
	})
	ctx := smokeTestDispatchContext(identity.WithIdentity(t.Context(), ambient), tenantUUID, "smoke-tenant")

	resolved := tenantcontext.ExecutionTenantIdentityFromContext(ctx)
	if resolved.TenantUUID != tenantUUID.String() || resolved.TenantID != "smoke-tenant" {
		t.Errorf("execution tenant = %+v, want UUID %s and ID smoke-tenant", resolved, tenantUUID)
	}
	actor := identity.FromContext(ctx)
	if actor.ActorID != ambient.ActorID || actor.SessionID != ambient.SessionID {
		t.Errorf("actor identity = %+v, want actor/session preserved from %+v", actor, ambient)
	}
}

func TestSmokeRun_Script_PendingRunResumesWithoutDispatch(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	test := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.resume", moduleName: "scriptfake_resume", displayName: "Script Fake Resume",
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, test)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_resume")

	for i := 0; i < 2; i++ {
		got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_resume"})
		if got.Code != http.StatusOK {
			t.Fatalf("run %d got %d: %s", i+1, got.Code, got.Body)
		}
	}
	if len(h.dispatcher.executeScripts) != 1 {
		t.Errorf("dispatcher.ExecuteScript called %d times, want 1", len(h.dispatcher.executeScripts))
	}
}

func TestSmokeRun_Script_ReconcilesAfterRunIDPersistenceFailure(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	flakyStore := &failUpsertSmokeStore{
		SmokeTestStore: h.smokeStore,
		failOnCall:     1,
	}
	h.smokeStore = flakyStore
	h.srv.smokeStore = flakyStore

	test := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.reconcile", moduleName: "scriptfake_reconcile", displayName: "Script Fake Reconcile",
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, test)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_reconcile")

	starts := 0
	startedRuns := map[string]string{}
	h.dispatcher.executeScriptFn = func(_, _, workflowID string, _ map[string]any) (SmokeTestWorkflowExecution, error) {
		if _, ok := startedRuns[workflowID]; ok {
			// Temporal can confirm an existing execution without returning its run
			// ID. The non-nil empty pointer persisted by the runner still records
			// that dispatch was accepted, and polling uses the workflow ID.
			return SmokeTestWorkflowExecution{WorkflowID: workflowID}, nil
		}
		starts++
		runID := "run-" + workflowID
		startedRuns[workflowID] = runID
		return SmokeTestWorkflowExecution{WorkflowID: workflowID, RunID: runID}, nil
	}

	first := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_reconcile"})
	if first.Code != http.StatusInternalServerError {
		t.Fatalf("first run got %d, want 500 from run-id persistence failure: %s", first.Code, first.Body)
	}
	interrupted, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, test.ID())
	if err != nil {
		t.Fatalf("load dispatch intent: %v", err)
	}
	if interrupted.Status != string(modules.SmokeTestPending) || interrupted.RunID != nil {
		t.Fatalf("interrupted row = %+v, want pending intent without run ID", interrupted)
	}
	if interrupted.Attempt != 1 {
		t.Fatalf("interrupted Attempt = %d, want 1", interrupted.Attempt)
	}

	second := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_reconcile"})
	if second.Code != http.StatusOK {
		t.Fatalf("retry got %d: %s", second.Code, second.Body)
	}
	if len(h.dispatcher.executeScripts) != 2 {
		t.Errorf("ExecuteScript calls = %d, want 2 (start then reconcile)", len(h.dispatcher.executeScripts))
	}
	if starts != 1 {
		t.Errorf("logical workflow starts = %d, want 1", starts)
	}
	reconciled, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, test.ID())
	if err != nil {
		t.Fatalf("load reconciled row: %v", err)
	}
	if reconciled.RunID == nil || *reconciled.RunID != "" {
		t.Errorf("reconciled RunID = %v, want non-nil dispatch confirmation", reconciled.RunID)
	}
	third := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_reconcile"})
	if third.Code != http.StatusOK {
		t.Fatalf("second retry got %d: %s", third.Code, third.Body)
	}
	if len(h.dispatcher.executeScripts) != 2 {
		t.Errorf("ExecuteScript calls after confirmed empty run ID = %d, want 2", len(h.dispatcher.executeScripts))
	}
}

func TestSmokeRun_Script_TerminalResultStartsNewAttempt(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	test := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.retry", moduleName: "scriptfake_retry", displayName: "Script Fake Retry",
			interpretResults: []modules.SmokeTestResult{
				{Status: modules.SmokeTestFailed, Message: "try again"},
			},
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, test)
	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_retry")

	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_retry"}); got.Code != http.StatusOK {
		t.Fatalf("first run got %d: %s", got.Code, got.Body)
	}
	if got := postSmokePoll(t, h.srv, tenantUUID, configID, test.ID()); got.Code != http.StatusOK {
		t.Fatalf("poll got %d: %s", got.Code, got.Body)
	}
	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_retry"}); got.Code != http.StatusOK {
		t.Fatalf("retry got %d: %s", got.Code, got.Body)
	}
	if len(h.dispatcher.executeScripts) != 2 {
		t.Fatalf("ExecuteScript calls = %d, want 2", len(h.dispatcher.executeScripts))
	}
	if h.dispatcher.executeScripts[0].WorkflowID == h.dispatcher.executeScripts[1].WorkflowID {
		t.Errorf("terminal retry reused workflow ID %q, want a new durable attempt", h.dispatcher.executeScripts[0].WorkflowID)
	}
	row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, test.ID())
	if err != nil {
		t.Fatalf("load retry row: %v", err)
	}
	if row.Attempt != 2 {
		t.Errorf("retry Attempt = %d, want 2", row.Attempt)
	}
}

func TestSmokeRun_Script_TerminalRetryPreservesAttemptAcrossFailures(t *testing.T) {
	testCases := []struct {
		name           string
		failAfterStart bool
		wantCode       int
	}{
		{name: "before workflow start", wantCode: http.StatusServiceUnavailable},
		{name: "after start before run ID persistence", failAfterStart: true, wantCode: http.StatusInternalServerError},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSmokeTestServerHarness(t)
			moduleName := "scriptfake_retry_failure_" + strings.ReplaceAll(tc.name, " ", "_")
			test := &fakeScriptSmokeTest{
				fakeSmokeTest: &fakeSmokeTest{
					id: "scriptfake." + moduleName, moduleName: moduleName, displayName: "Script Fake Retry Failure",
					interpretResults: []modules.SmokeTestResult{
						{Status: modules.SmokeTestFailed, Message: "retry me"},
					},
				},
				scriptName:   "scriptfake.star",
				functionName: "smoke",
				buildArgsFn: func(inputs json.RawMessage) (map[string]any, error) {
					if len(inputs) == 0 {
						return map[string]any{}, nil
					}
					var args map[string]any
					if err := json.Unmarshal(inputs, &args); err != nil {
						return nil, err
					}
					return args, nil
				},
			}
			registerFakeSmokeTest(t, test)
			tenantUUID, configID := createConfiguringTenantForSmoke(t, h, moduleName)

			if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": moduleName}); got.Code != http.StatusOK {
				t.Fatalf("initial run got %d: %s", got.Code, got.Body)
			}
			if got := postSmokePoll(t, h.srv, tenantUUID, configID, test.ID()); got.Code != http.StatusOK {
				t.Fatalf("initial poll got %d: %s", got.Code, got.Body)
			}

			if tc.failAfterStart {
				flakyStore := &failUpsertSmokeStore{SmokeTestStore: h.smokeStore, failOnCall: 1}
				h.smokeStore = flakyStore
				h.srv.smokeStore = flakyStore
			}
			logicalStarts := 0
			failedBeforeStart := false
			startedWorkflowID := ""
			h.dispatcher.executeScriptFn = func(_, _, workflowID string, argsMap map[string]any) (SmokeTestWorkflowExecution, error) {
				if argsMap["host"] != "original" {
					t.Errorf("durable attempt args host = %v, want original", argsMap["host"])
				}
				if !tc.failAfterStart && !failedBeforeStart {
					failedBeforeStart = true
					return SmokeTestWorkflowExecution{}, errors.New("injected pre-start dispatch failure")
				}
				if startedWorkflowID == "" {
					logicalStarts++
					startedWorkflowID = workflowID
				}
				if workflowID != startedWorkflowID {
					t.Fatalf("retry workflow ID = %q, want durable %q", workflowID, startedWorkflowID)
				}
				return SmokeTestWorkflowExecution{WorkflowID: workflowID, RunID: "run-retry"}, nil
			}

			failed := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{
				"module_name": moduleName,
				"inputs":      map[string]any{"host": "original"},
			})
			if failed.Code != tc.wantCode {
				t.Fatalf("failed retry got %d, want %d: %s", failed.Code, tc.wantCode, failed.Body)
			}
			pending, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, test.ID())
			if err != nil {
				t.Fatalf("load interrupted retry: %v", err)
			}
			if pending.Attempt != 2 || pending.RunID != nil {
				t.Fatalf("interrupted retry row = %+v, want attempt 2 without run ID", pending)
			}
			var durableInputs map[string]any
			if err := json.Unmarshal(pending.InputsJSON, &durableInputs); err != nil {
				t.Fatalf("decode durable inputs: %v", err)
			}
			if durableInputs["host"] != "original" {
				t.Errorf("durable inputs host = %v, want original", durableInputs["host"])
			}

			retried := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{
				"module_name": moduleName,
				"inputs":      map[string]any{"host": "changed"},
			})
			if retried.Code != http.StatusOK {
				t.Fatalf("recovered retry got %d: %s", retried.Code, retried.Body)
			}
			if logicalStarts != 1 {
				t.Errorf("logical workflow starts = %d, want 1", logicalStarts)
			}
			calls := h.dispatcher.executeScripts
			if len(calls) != 3 {
				t.Fatalf("ExecuteScript calls = %d, want 3", len(calls))
			}
			if calls[0].WorkflowID == calls[1].WorkflowID {
				t.Errorf("terminal retry reused prior workflow ID %q", calls[0].WorkflowID)
			}
			if calls[1].WorkflowID != calls[2].WorkflowID {
				t.Errorf("interrupted attempt changed workflow ID from %q to %q", calls[1].WorkflowID, calls[2].WorkflowID)
			}
		})
	}
}

// TestSmokePoll_Script_InterpretsResult confirms ScriptSmokeTest's
// InterpretResult is invoked during /poll alongside the WorkflowSmokeTest
// branch. The runner picks the right interpreter via smokeTestResultInterpreter.
func TestSmokePoll_Script_InterpretsResult(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.poll", moduleName: "scriptfake_poll", displayName: "Script Fake Poll",
			interpretResults: []modules.SmokeTestResult{
				{Status: modules.SmokeTestPassed, Message: "script completed"},
			},
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, sc)

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_poll")

	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_poll"}); got.Code != http.StatusOK {
		t.Fatalf("run got %d: %s", got.Code, got.Body)
	}

	got := postSmokePoll(t, h.srv, tenantUUID, configID, "scriptfake.poll")
	if got.Code != http.StatusOK {
		t.Fatalf("poll got %d: %s", got.Code, got.Body)
	}
	if got.Resp.Result.Status != string(modules.SmokeTestPassed) {
		t.Errorf("poll result status = %q, want passed", got.Resp.Result.Status)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationValidated) {
		t.Errorf("ConfigValidationStatus = %q, want validated", got.Resp.ConfigValidationStatus)
	}
}

// TestSmokePoll_Script_StillRunning verifies the bounded long-poll: when the
// dispatcher reports the workflow has not terminated, /poll echoes the pending
// row (so the client re-polls) without upserting a terminal result or flipping
// the config aggregate off pending.
func TestSmokePoll_Script_StillRunning(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.running", moduleName: "scriptfake_running", displayName: "Script Fake Running",
			interpretResults: []modules.SmokeTestResult{
				{Status: modules.SmokeTestPassed, Message: "should not be reached"},
			},
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, sc)

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_running")

	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_running"}); got.Code != http.StatusOK {
		t.Fatalf("run got %d: %s", got.Code, got.Body)
	}

	h.dispatcher.resultFn = func(_ string, _ any) (error, error) { return nil, errSmokeTestStillRunning }

	got := postSmokePoll(t, h.srv, tenantUUID, configID, "scriptfake.running")
	if got.Code != http.StatusOK {
		t.Fatalf("poll got %d: %s", got.Code, got.Body)
	}
	if got.Resp.Result.Status != string(modules.SmokeTestPending) {
		t.Errorf("poll result status = %q, want pending (workflow still running)", got.Resp.Result.Status)
	}
	if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationPending) {
		t.Errorf("ConfigValidationStatus = %q, want pending", got.Resp.ConfigValidationStatus)
	}

	row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, "scriptfake.running")
	if err != nil {
		t.Fatalf("Get smoke row: %v", err)
	}
	if row.Status != string(modules.SmokeTestPending) {
		t.Errorf("persisted row.Status = %q, want pending (still-running poll must not upsert terminal)", row.Status)
	}
}

// TestSmokePoll_Script_OperationalErrorLeavesPending verifies that transient
// Temporal failures remain retryable instead of being interpreted and stored
// as a failed smoke test.
func TestSmokePoll_Script_OperationalErrorLeavesPending(t *testing.T) {
	h := newSmokeTestServerHarness(t)
	sc := &fakeScriptSmokeTest{
		fakeSmokeTest: &fakeSmokeTest{
			id: "scriptfake.transient", moduleName: "scriptfake_transient", displayName: "Script Fake Transient",
			interpretResults: []modules.SmokeTestResult{
				{Status: modules.SmokeTestFailed, Message: "should not be reached"},
			},
		},
		scriptName:   "scriptfake.star",
		functionName: "smoke",
		argsMap:      map[string]any{},
	}
	registerFakeSmokeTest(t, sc)

	tenantUUID, configID := createConfiguringTenantForSmoke(t, h, "scriptfake_transient")
	if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": "scriptfake_transient"}); got.Code != http.StatusOK {
		t.Fatalf("run got %d: %s", got.Code, got.Body)
	}

	h.dispatcher.resultFn = func(_ string, _ any) (error, error) {
		return nil, errors.New("temporal query unavailable")
	}
	got := postSmokePoll(t, h.srv, tenantUUID, configID, "scriptfake.transient")
	if got.Code != http.StatusInternalServerError {
		t.Fatalf("poll got %d, want 500: %s", got.Code, got.Body)
	}
	if sc.interpretIdx != 0 {
		t.Errorf("InterpretResult called %d times for an operational error", sc.interpretIdx)
	}

	row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, "scriptfake.transient")
	if err != nil {
		t.Fatalf("Get smoke row: %v", err)
	}
	if row.Status != string(modules.SmokeTestPending) {
		t.Errorf("persisted row.Status = %q, want pending", row.Status)
	}
	cfg, err := h.store.GetConfigByID(t.Context(), tenantUUID, configID)
	if err != nil {
		t.Fatalf("Get config: %v", err)
	}
	if cfg.ValidationStatus != tenantstore.ConfigValidationPending {
		t.Errorf("config.ValidationStatus = %q, want pending", cfg.ValidationStatus)
	}
}

// TestSmokePoll_Script_WorkflowFailureIsErrored verifies that a workflow that
// ended without returning a verdict is persisted as an errored check, not a
// failed one, without consulting InterpretResult, and that it still blocks the
// config. The reason detail lets a caller tell a timeout from a crash.
func TestSmokePoll_Script_WorkflowFailureIsErrored(t *testing.T) {
	testCases := []struct {
		name        string
		workflowErr error
		wantReason  string
	}{
		{name: "failed", workflowErr: errors.New("activity exhausted retries"), wantReason: "workflow_failed"},
		{name: "timeout", workflowErr: fmt.Errorf("workflow execution error: %w", temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)), wantReason: "timeout"},
		{name: "canceled", workflowErr: fmt.Errorf("workflow execution error: %w", temporal.NewCanceledError()), wantReason: "canceled"},
		{name: "terminated", workflowErr: fmt.Errorf("workflow execution error: %w", &temporal.TerminatedError{}), wantReason: "terminated"},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSmokeTestServerHarness(t)
			moduleName := "scriptfake_errored_" + tc.name
			sc := &fakeScriptSmokeTest{
				fakeSmokeTest: &fakeSmokeTest{
					id: "scriptfake." + moduleName, moduleName: moduleName, displayName: "Script Fake Errored",
					interpretResults: []modules.SmokeTestResult{
						{Status: modules.SmokeTestPassed, Message: "should not be reached"},
					},
				},
				scriptName:   "scriptfake.star",
				functionName: "smoke",
				argsMap:      map[string]any{},
			}
			registerFakeSmokeTest(t, sc)

			tenantUUID, configID := createConfiguringTenantForSmoke(t, h, moduleName)
			if got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": moduleName}); got.Code != http.StatusOK {
				t.Fatalf("run got %d: %s", got.Code, got.Body)
			}

			h.dispatcher.resultFn = func(_ string, _ any) (error, error) {
				return tc.workflowErr, nil
			}
			got := postSmokePoll(t, h.srv, tenantUUID, configID, sc.ID())
			if got.Code != http.StatusOK {
				t.Fatalf("poll got %d: %s", got.Code, got.Body)
			}
			if got.Resp.Result.Status != string(modules.SmokeTestError) {
				t.Errorf("poll result status = %q, want error", got.Resp.Result.Status)
			}
			if got.Resp.Result.Details["reason"] != tc.wantReason {
				t.Errorf("Details[reason] = %q, want %q", got.Resp.Result.Details["reason"], tc.wantReason)
			}
			if sc.interpretIdx != 0 {
				t.Errorf("InterpretResult called %d times for a workflow failure", sc.interpretIdx)
			}

			row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, sc.ID())
			if err != nil {
				t.Fatalf("Get smoke row: %v", err)
			}
			if row.Status != string(modules.SmokeTestError) {
				t.Errorf("persisted row.Status = %q, want error", row.Status)
			}
			cfg, err := h.store.GetConfigByID(t.Context(), tenantUUID, configID)
			if err != nil {
				t.Fatalf("Get config: %v", err)
			}
			if cfg.ValidationStatus != tenantstore.ConfigValidationFailed {
				t.Errorf("config.ValidationStatus = %q, want failed", cfg.ValidationStatus)
			}
			if cfg.ValidationError == nil || !strings.Contains(*cfg.ValidationError, "could not run: "+sc.ID()) {
				t.Errorf("config.ValidationError = %v, want it to name %s as unable to run", cfg.ValidationError, sc.ID())
			}

			// An errored row is terminal, so a later poll must not re-query Temporal.
			polls := len(h.dispatcher.getResults)
			if again := postSmokePoll(t, h.srv, tenantUUID, configID, sc.ID()); again.Resp.Result.Status != string(modules.SmokeTestError) {
				t.Errorf("repeat poll status = %q, want error", again.Resp.Result.Status)
			}
			if len(h.dispatcher.getResults) != polls {
				t.Error("repeat poll re-queried Temporal for a terminal errored row")
			}
		})
	}
}

// TestSmokeRun_Script_DispatchErrorRouting verifies that a draft config that
// cannot run the smoke test's script is recorded as a failed check, while any
// other dispatch failure returns 503 and leaves the row pending for a retry.
func TestSmokeRun_Script_DispatchErrorRouting(t *testing.T) {
	testCases := []struct {
		name        string
		dispatchErr error
		wantCode    int
		wantStatus  modules.SmokeTestStatus
	}{
		{
			name:        "unusable config",
			dispatchErr: fmt.Errorf("core.ExecuteWorkflow: failed to load script: %w: undefined: command", core.ErrRequestedConfigVersionCannotLoadScript),
			wantCode:    http.StatusOK,
			wantStatus:  modules.SmokeTestFailed,
		},
		{
			name:        "temporal unavailable",
			dispatchErr: errors.New("core.ExecuteWorkflow: connection refused"),
			wantCode:    http.StatusServiceUnavailable,
			wantStatus:  modules.SmokeTestPending,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSmokeTestServerHarness(t)
			moduleName := "scriptfake_dispatch_" + strings.ReplaceAll(tc.name, " ", "_")
			sc := &fakeScriptSmokeTest{
				fakeSmokeTest: &fakeSmokeTest{id: "scriptfake." + moduleName, moduleName: moduleName, displayName: "Script Fake Dispatch"},
				scriptName:    "scriptfake.star",
				functionName:  "smoke",
				argsMap:       map[string]any{},
			}
			registerFakeSmokeTest(t, sc)
			tenantUUID, configID := createConfiguringTenantForSmoke(t, h, moduleName)

			h.dispatcher.executeScriptFn = func(_, _, _ string, _ map[string]any) (SmokeTestWorkflowExecution, error) {
				return SmokeTestWorkflowExecution{}, tc.dispatchErr
			}
			got := postSmokeRun(t, h.srv, tenantUUID, configID, map[string]any{"module_name": moduleName})
			if got.Code != tc.wantCode {
				t.Fatalf("run got %d, want %d: %s", got.Code, tc.wantCode, got.Body)
			}

			row, err := h.smokeStore.Get(t.Context(), tenantUUID.String(), configID, sc.ID())
			if err != nil {
				t.Fatalf("Get smoke row: %v", err)
			}
			if row.Status != string(tc.wantStatus) {
				t.Errorf("persisted row.Status = %q, want %q", row.Status, tc.wantStatus)
			}
			if row.RunID != nil {
				t.Errorf("row.RunID = %q, want nil because no workflow started", *row.RunID)
			}
			if tc.wantStatus == modules.SmokeTestFailed {
				if len(got.Resp.Results) != 1 || got.Resp.Results[0].Status != string(modules.SmokeTestFailed) {
					t.Fatalf("run results = %+v, want one failed result", got.Resp.Results)
				}
				if got.Resp.Results[0].Details["reason"] != "config_cannot_load_script" {
					t.Errorf("Details[reason] = %q, want config_cannot_load_script", got.Resp.Results[0].Details["reason"])
				}
				if got.Resp.ConfigValidationStatus != string(tenantstore.ConfigValidationFailed) {
					t.Errorf("ConfigValidationStatus = %q, want failed", got.Resp.ConfigValidationStatus)
				}
			}
		})
	}
}
