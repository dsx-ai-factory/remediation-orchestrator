// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package onboarding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/smokescripts"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/smoketeststore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// neverRunStatus is returned for eligible tests with no persisted row yet; it
// is not part of modules.SmokeTestStatus because "never run" is a presentation
// concern, not a workflow state.
const neverRunStatus = "never_run"

// errSmokeTestInput wraps a BuildArgs failure from missing/invalid client input.
// Callers map this to 422 rather than 500.
var errSmokeTestInput = errors.New("invalid smoke test input")

// errSmokeTestStillRunning signals that the bounded poll wait elapsed before
// the smoke-test workflow terminated. It is not a check failure: the caller
// leaves the row pending and the client re-polls after its interval.
var errSmokeTestStillRunning = errors.New("smoke test still running")

// smokeTestPollWait bounds a single /poll's server-side wait on the workflow.
// The client re-polls on a pending response, so this is the long-poll window,
// not a deadline for the whole smoke test — a slow test simply spans several
// polls instead of pinning one HTTP connection for its full duration.
const smokeTestPollWait = 10 * time.Second

var errSmokeTestDispatch = errors.New("smoke test could not be dispatched")

// SmokeTestWorkflowExecution identifies the physical Temporal execution
// created or reused for a script smoke test.
type SmokeTestWorkflowExecution struct {
	WorkflowID string
	RunID      string
}

// SmokeTestWorkflowDispatcher abstracts dispatch + result-poll so the runner
// can be tested without a live cluster.
type SmokeTestWorkflowDispatcher interface {
	// ExecuteScript starts or attaches to a Starlark function on the tenant
	// worker. The same workflowID must never create a second execution; the
	// runner allocates a new durable workflowID when a terminal test is retried.
	// configRef pins the draft config under validation
	// so both the dispatch-time compile and the worker-time execution build the
	// runtime from it rather than the tenant's active config, which a tenant
	// being onboarded does not have yet. The SHA makes the pin exact: if the
	// draft is edited between dispatch and execution the worker fetch fails
	// rather than silently running against a different config version.
	ExecuteScript(ctx context.Context, scriptName, fnName, workflowID string, configRef tenant.ConfigRef, argsMap map[string]any) (SmokeTestWorkflowExecution, error)
	// GetResult waits up to smokeTestPollWait for the workflow to terminate,
	// then decodes the script function's return value into resultPtr. fnName is
	// the Starlark function name (script workflows publish their return value
	// via a "<fnName>:getQueryResult" query, not the workflow completion
	// result). If the workflow is still running when the bounded wait elapses,
	// it returns errSmokeTestStillRunning so the caller keeps the row pending
	// instead of pinning the HTTP connection for the workflow's full duration.
	// workflowErr is non-nil only when the workflow completed with a terminal
	// execution failure; the runner reports it as SmokeTestError without
	// calling InterpretResult. err is
	// reserved for operational polling failures (including query and decode
	// errors), which callers must leave pending so a later poll can retry.
	GetResult(ctx context.Context, workflowID, fnName string, resultPtr any) (workflowErr, err error)
}

// temporalSmokeTestDispatcher is the production SmokeTestWorkflowDispatcher.
// The Temporal client is resolved per-request via temporalutil.ClientFromContext;
// ExecuteScript routes through *core.Maestro for script loading and arg typing.
type temporalSmokeTestDispatcher struct {
	taskQueue string
	core      *core.Maestro
}

// NewTemporalSmokeTestDispatcher returns the production dispatcher. Tests should
// provide their own SmokeTestWorkflowDispatcher implementation.
func NewTemporalSmokeTestDispatcher(taskQueue string, m *core.Maestro) SmokeTestWorkflowDispatcher {
	return &temporalSmokeTestDispatcher{taskQueue: taskQueue, core: m}
}

// ExecuteScript dispatches via core.Maestro.ExecuteWorkflow, reusing workflowID
// so retries against the same (configID, smokeTestID) pair resume the same run.
func (d *temporalSmokeTestDispatcher) ExecuteScript(ctx context.Context, scriptName, fnName, workflowID string, configRef tenant.ConfigRef, argsMap map[string]any) (SmokeTestWorkflowExecution, error) {
	if d.core == nil {
		return SmokeTestWorkflowExecution{}, errors.New("script smoke test dispatch requires core.Maestro; pass it via NewTemporalSmokeTestDispatcher")
	}
	run, err := d.core.ExecuteWorkflow(ctx, smokeTestWorkflowRequest(d.taskQueue, scriptName, fnName, workflowID, configRef, argsMap))
	if err != nil {
		var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &alreadyStarted) {
			physicalWorkflowID, resolveErr := d.core.TenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(workflowID))
			if resolveErr != nil {
				return SmokeTestWorkflowExecution{}, fmt.Errorf("resolve existing smoke test workflow ID: %w", resolveErr)
			}
			return SmokeTestWorkflowExecution{WorkflowID: physicalWorkflowID, RunID: alreadyStarted.RunId}, nil
		}
		return SmokeTestWorkflowExecution{}, fmt.Errorf("core.ExecuteWorkflow: %w", err)
	}
	return SmokeTestWorkflowExecution{WorkflowID: run.GetID(), RunID: run.GetRunID()}, nil
}

// smokeTestWorkflowRequest builds the script-workflow dispatch request for a
// smoke test. Smoke-test scripts are served from the binary's embedded files,
// so it pins the deterministic embedded script ID — making the worker load the
// script by ID and bypass blue-green version selection — and skips indexing,
// since these runs are tracked in the smoke-test store, not the script-run
// index. Split out so the pinning is unit-testable without a live Temporal
// client.
func smokeTestWorkflowRequest(taskQueue, scriptName, fnName, workflowID string, configRef tenant.ConfigRef, argsMap map[string]any) core.WorkflowExecutionRequest {
	scriptID := smokescripts.ID(scriptName)
	return core.WorkflowExecutionRequest{
		ScriptName:   scriptName,
		WorkflowName: fnName,
		WorkflowID:   workflowID,
		TaskQueue:    taskQueue,
		Args:         argsMap,
		ConfigRef:    configRef,
		ScriptID:     &scriptID,
		Options: []core.ExecuteWorkflowOption{
			core.WithSkipIndexing(true),
			core.WithWorkflowIDReusePolicy(enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE),
			core.WithWorkflowIDConflictPolicy(enums.WORKFLOW_ID_CONFLICT_POLICY_USE_EXISTING),
		},
	}
}

func (d *temporalSmokeTestDispatcher) GetResult(ctx context.Context, workflowID, fnName string, resultPtr any) (error, error) {
	if d.core == nil || d.core.TenantWorkflowExecutor == nil {
		return nil, errors.New("script smoke test polling requires a tenant workflow executor")
	}
	physicalWorkflowID, resolveErr := d.core.TenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(workflowID))
	if resolveErr != nil {
		return nil, fmt.Errorf("resolve smoke test workflow ID: %w", resolveErr)
	}
	c := temporalutil.ClientFromContext(ctx)
	if c == nil {
		return nil, errors.New("temporal client not present in request context")
	}
	// Script workflows complete with a nil result and publish their Starlark
	// return value via a "<fnName>:getQueryResult" query handler (see
	// scriptworkflow.GetScriptWorkflowDefinition). Await completion first so a
	// workflow-level error surfaces — the runner reports that as an errored
	// check — then read the return value from the query, mirroring
	// core.activities.getWorkflowQueryResult.
	//
	// Bound the wait so a still-running test hands control back to the client
	// (which re-polls) rather than holding the connection for the whole run.
	// Distinguish our own poll deadline (still running → keep pending) from the
	// request context being cancelled (client gone → propagate). Key off the
	// error Get returned rather than a post-hoc waitCtx snapshot, which a client
	// disconnect racing the deadline would make nondeterministic; ctx.Err()
	// still gates out a parent deadline so only our own timeout is treated as
	// still-running.
	waitCtx, cancel := context.WithTimeout(ctx, smokeTestPollWait)
	defer cancel()
	if err := c.GetWorkflow(waitCtx, physicalWorkflowID, "").Get(waitCtx, nil); err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return nil, errSmokeTestStillRunning
		}
		var workflowErr *temporal.WorkflowExecutionError
		if errors.As(err, &workflowErr) {
			return err, nil
		}
		return nil, fmt.Errorf("wait for smoke test workflow completion: %w", err)
	}
	qv, err := c.QueryWorkflow(ctx, physicalWorkflowID, "", fmt.Sprintf("%s:%s", fnName, scriptrt.WorkFlowQueryName))
	if err != nil {
		return nil, fmt.Errorf("query smoke test result: %w", err)
	}
	if qv == nil {
		return nil, errors.New("query smoke test result returned no value")
	}
	if err := qv.Get(resultPtr); err != nil {
		return nil, fmt.Errorf("decode smoke test query result: %w", err)
	}
	return nil, nil
}

// smokeTestWorkflowID builds the Temporal workflow ID. Attempt zero is the
// legacy pre-generation ID; durable attempts start at one.
func smokeTestWorkflowID(configID int64, smokeTestID string, attempt int) string {
	base := fmt.Sprintf("smoke_%d_%s", configID, smokeTestID)
	if attempt == 0 {
		return base
	}
	return fmt.Sprintf("%s_%d", base, attempt)
}

// smokeTestResultInterpreter returns the test's InterpretResult closure.
// pollable=false for InProcessSmokeTests, which run synchronously and have no
// Temporal workflow to poll.
func smokeTestResultInterpreter(t modules.SmokeTest) (func(any) modules.SmokeTestResult, bool) {
	if test, ok := t.(modules.ScriptSmokeTest); ok {
		return test.InterpretResult, true
	}
	return nil, false
}

// workflowErrorResult reports a smoke-test workflow that ended without returning a verdict
func workflowErrorResult(workflowErr error) modules.SmokeTestResult {
	reason, message := "workflow_failed", "smoke test workflow failed before returning a result"
	var (
		timeoutErr    *temporal.TimeoutError
		canceledErr   *temporal.CanceledError
		terminatedErr *temporal.TerminatedError
	)
	switch {
	case errors.As(workflowErr, &timeoutErr):
		reason, message = "timeout", "smoke test workflow timed out"
	case errors.As(workflowErr, &canceledErr):
		reason, message = "canceled", "smoke test workflow was canceled"
	case errors.As(workflowErr, &terminatedErr):
		reason, message = "terminated", "smoke test workflow was terminated"
	}
	return modules.SmokeTestResult{
		Status:  modules.SmokeTestError,
		Message: message,
		Details: map[string]string{"reason": reason, "error": workflowErr.Error()},
	}
}

// requestedConfigVersionCannotLoadScriptResult reports a draft config under
// test that cannot load the smoke test's script
func requestedConfigVersionCannotLoadScriptResult(dispatchErr error) modules.SmokeTestResult {
	return modules.SmokeTestResult{
		Status:  modules.SmokeTestFailed,
		Message: "configuration cannot load this smoke test's script",
		Details: map[string]string{"reason": "config_cannot_load_script", "error": dispatchErr.Error()},
	}
}

func isTerminalSmokeTestStatus(status string) bool {
	switch modules.SmokeTestStatus(status) {
	case modules.SmokeTestPassed, modules.SmokeTestFailed, modules.SmokeTestError, modules.SmokeTestSkipped:
		return true
	}
	return false
}

// runSmokeTestsRequest is the JSON body for POST .../smoketest/run.
type runSmokeTestsRequest struct {
	ModuleName string          `json:"module_name"`
	Inputs     json.RawMessage `json:"inputs,omitempty"`
}

// smokeTestResultDTO is the wire shape for one smoke-test result, shared by
// /run, /poll, and the list endpoint. Workflow/run IDs are omitted; deep links
// go in EvidenceURL.
type smokeTestResultDTO struct {
	SmokeTestID string            `json:"smoke_test_id"`
	ModuleName  string            `json:"module_name"`
	DisplayName string            `json:"display_name"`
	Status      string            `json:"status"`
	Message     string            `json:"message,omitempty"`
	Details     map[string]string `json:"details,omitempty"`
	EvidenceURL string            `json:"evidence_url,omitempty"`
}

// smokeTestRunResponse is returned by /smoketest/run.
type smokeTestRunResponse struct {
	Results                []smokeTestResultDTO `json:"results"`
	ConfigValidationStatus string               `json:"config_validation_status"`
}

// handleRunSmokeTests fires every smoke test for the named module. In-process
// tests run synchronously; script tests are dispatched and returned as pending.
// Returns per-test results and the recomputed aggregate config status.
func (s *Server) handleRunSmokeTests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	tenantUUID, configID, ok := s.parseSmokeTestPath(w, r)
	if !ok {
		return
	}

	var req runSmokeTestsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	moduleName := strings.TrimSpace(req.ModuleName)
	if moduleName == "" {
		http.Error(w, "module_name is required", http.StatusBadRequest)
		return
	}

	tenant, cfg, ok := s.loadSmokeTestTarget(w, ctx, tenantUUID, configID)
	if !ok {
		return
	}

	tests := modules.ListSmokeTestsForModule(moduleName)
	if len(tests) == 0 {
		// No tests registered for this module — don't block the wizard.
		s.respondWithEmptyRunResults(w, ctx, tenantUUID, configID)
		return
	}

	sc := modules.SmokeTestContext{
		Identity:         identity.ForUser(auth.UserIDFromContext(ctx), ""),
		TenantConfigTOML: cfg.ConfigTOML,
		ConfigID:         configID,
	}

	results := make([]smokeTestResultDTO, 0, len(tests))
	ranBy := auth.UserIDFromContext(ctx)
	for _, t := range tests {
		dto, err := s.executeSmokeTest(ctx, t, sc, req.Inputs, tenant.UUID, derefStr(tenant.ID), configID, cfg.ConfigSHA, ranBy)
		if err != nil {
			if errors.Is(err, errSmokeTestInput) {
				http.Error(w, err.Error(), http.StatusUnprocessableEntity)
				return
			}
			s.logger.Error("smoke test infra error", "error", err, "smoke_test_id", t.ID(), "tenant_uuid", tenantUUID, "config_id", configID)
			if errors.Is(err, errSmokeTestDispatch) {
				http.Error(w, fmt.Sprintf("smoke test %q could not be dispatched; retry the run", t.ID()), http.StatusServiceUnavailable)
				return
			}
			http.Error(w, fmt.Sprintf("smoke test %q failed", t.ID()), http.StatusInternalServerError)
			return
		}
		results = append(results, dto)
	}

	finalStatus, err := s.recomputeConfigStatus(ctx, tenantUUID, configID)
	if err != nil {
		s.logger.Error("recompute config status", "error", err, "tenant_uuid", tenantUUID, "config_id", configID)
		http.Error(w, "Failed to recompute config status", http.StatusInternalServerError)
		return
	}

	writeJSON(w, smokeTestRunResponse{
		Results:                results,
		ConfigValidationStatus: string(finalStatus),
	})
}

// handleSkipSmokeTests records every check for one module as skipped so the
// saved configuration can advance without executing its smoke tests.
func (s *Server) handleSkipSmokeTests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tenantUUID, configID, ok := s.parseSmokeTestPath(w, r)
	if !ok {
		return
	}

	var req runSmokeTestsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	moduleName := strings.TrimSpace(req.ModuleName)
	if moduleName == "" {
		http.Error(w, "module_name is required", http.StatusBadRequest)
		return
	}

	tenant, _, ok := s.loadSmokeTestTarget(w, ctx, tenantUUID, configID)
	if !ok {
		return
	}
	tests := modules.ListSmokeTestsForModule(moduleName)
	if len(tests) == 0 {
		s.respondWithEmptyRunResults(w, ctx, tenantUUID, configID)
		return
	}

	ranBy := auth.UserIDFromContext(ctx)
	results := make([]smokeTestResultDTO, 0, len(tests))
	for _, test := range tests {
		row, err := s.smokeStore.Get(ctx, tenantUUID.String(), configID, test.ID())
		if errors.Is(err, smoketeststore.ErrNotFound) {
			row = smoketeststore.SmokeTestRow{
				TenantUUID: tenant.UUID,
				ConfigID:   configID,
				WorkflowID: test.ID(),
				ModuleName: test.ModuleName(),
			}
		} else if err != nil {
			s.logger.Error("load smoke test row to skip", "error", err, "smoke_test_id", test.ID())
			http.Error(w, "Failed to save skipped checks", http.StatusInternalServerError)
			return
		}
		row.Status = string(modules.SmokeTestSkipped)
		row.Message = "Checks skipped"
		row.DetailsJSON = nil
		row.EvidenceURL = nil
		row.RunID = nil
		row.InputsJSON = nil
		row.RanBy = optionalStringPtr(ranBy)
		row.RanAt = time.Now()
		if upsertErr := s.smokeStore.Upsert(ctx, row); upsertErr != nil {
			s.logger.Error("save skipped smoke test", "error", upsertErr, "smoke_test_id", test.ID())
			http.Error(w, "Failed to save skipped checks", http.StatusInternalServerError)
			return
		}
		dto, err := rowToDTO(row, test)
		if err != nil {
			s.logger.Error("render skipped smoke test", "error", err, "smoke_test_id", test.ID())
			http.Error(w, "Failed to render skipped checks", http.StatusInternalServerError)
			return
		}
		results = append(results, dto)
	}

	finalStatus, err := s.recomputeConfigStatus(ctx, tenantUUID, configID)
	if err != nil {
		s.logger.Error("recompute config status after skip", "error", err, "tenant_uuid", tenantUUID, "config_id", configID)
		http.Error(w, "Failed to recompute config status", http.StatusInternalServerError)
		return
	}
	writeJSON(w, smokeTestRunResponse{Results: results, ConfigValidationStatus: string(finalStatus)})
}

// executeSmokeTest dispatches one smoke test and persists the result row.
// Returns a DTO mirroring what was persisted so /run can echo it without re-reading.
func (s *Server) executeSmokeTest(
	ctx context.Context,
	t modules.SmokeTest,
	sc modules.SmokeTestContext,
	inputs json.RawMessage,
	tenantUUID uuid.UUID,
	tenantID string,
	configID int64,
	configSHA string,
	ranBy string,
) (smokeTestResultDTO, error) {
	dto := smokeTestResultDTO{
		SmokeTestID: t.ID(),
		ModuleName:  t.ModuleName(),
		DisplayName: t.DisplayName(),
	}

	row := smoketeststore.SmokeTestRow{
		TenantUUID: tenantUUID,
		ConfigID:   configID,
		WorkflowID: t.ID(),
		ModuleName: t.ModuleName(),
	}
	if len(inputs) > 0 {
		row.InputsJSON = inputs
	}
	if ranBy != "" {
		row.RanBy = &ranBy
	}

	switch test := t.(type) {
	case modules.InProcessSmokeTest:
		res, err := test.Run(ctx, sc, inputs)
		if err != nil {
			return dto, fmt.Errorf("in-process Run: %w", err)
		}
		if err := applyResultToRow(&row, res); err != nil {
			return dto, err
		}
		applyResultToDTO(&dto, res)
	case modules.ScriptSmokeTest:
		_, buildErr := test.BuildArgs(sc, inputs)
		if buildErr != nil {
			if errors.Is(buildErr, modules.ErrInputRequired) {
				return dto, fmt.Errorf("%w: %w", errSmokeTestInput, buildErr)
			}
			return dto, fmt.Errorf("BuildArgs: %w", buildErr)
		}
		temporalUIBaseURL, err := smokeTestTemporalUIBaseURL(sc.TenantConfigTOML)
		if err != nil {
			return dto, err
		}
		configRef := tenant.ConfigRef{ConfigID: configID, ConfigSHA: configSHA}
		row.Status = string(modules.SmokeTestPending)
		row.Message = "dispatching script workflow"
		dispatch, err := s.smokeStore.BeginDispatch(ctx, row)
		if err != nil {
			return dto, fmt.Errorf("persist smoke test dispatch intent: %w", err)
		}
		if dispatch.RunID != nil {
			return rowToDTO(dispatch, t)
		}
		row = dispatch
		argsMap, err := test.BuildArgs(sc, dispatch.InputsJSON)
		if err != nil {
			return dto, fmt.Errorf("BuildArgs persisted inputs: %w", err)
		}
		workflowID := smokeTestWorkflowID(configID, t.ID(), row.Attempt)
		// The onboarding request runs under the operator's ambient tenant (e.g.
		// "default" from ?tenant=), but the smoke test must execute as the tenant
		// that owns the draft config. Scope the dispatch context to that tenant so
		// runtime/config resolution (and the worker memo) use it instead of the
		// ambient tenant.
		dispatchCtx := smokeTestDispatchContext(ctx, tenantUUID, tenantID)
		// Address the script by its module-scoped name so the pinned ID matches
		// the smokescripts overlay entry for this module's script, even when
		// several modules ship a file with the same basename.
		scopedScript := smokescripts.ScopedName(test.ModuleName(), test.ScriptName())
		execution, err := s.dispatcher.ExecuteScript(dispatchCtx, scopedScript, test.FunctionName(), workflowID, configRef, argsMap)
		if errors.Is(err, core.ErrRequestedConfigVersionCannotLoadScript) {
			res := requestedConfigVersionCannotLoadScriptResult(err)
			if applyErr := applyResultToRow(&row, res); applyErr != nil {
				return dto, applyErr
			}
			applyResultToDTO(&dto, res)
			break
		}
		if err != nil {
			return dto, fmt.Errorf("%w: %w", errSmokeTestDispatch, err)
		}
		row.Status = string(modules.SmokeTestPending)
		row.Message = "script workflow dispatched"
		row.RunID = &execution.RunID
		if evidenceURL := smokeTestTemporalEvidenceURL(temporalUIBaseURL, execution); evidenceURL != "" {
			row.EvidenceURL = &evidenceURL
			dto.EvidenceURL = evidenceURL
		}
		dto.Status = string(modules.SmokeTestPending)
		dto.Message = row.Message
	default:
		return dto, fmt.Errorf("smoke test %q implements neither InProcessSmokeTest nor ScriptSmokeTest", t.ID())
	}

	if err := s.smokeStore.Upsert(ctx, row); err != nil {
		return dto, fmt.Errorf("persist smoke test row: %w", err)
	}
	return dto, nil
}

func smokeTestDispatchContext(ctx context.Context, tenantUUID uuid.UUID, tenantID string) context.Context {
	tenantIdentity := identity.TenantIdentity{TenantUUID: tenantUUID.String(), TenantID: tenantID}
	ctx = tenant.NewContext(ctx, &tenant.TenantContext{
		SelectedTenants: []uuid.UUID{tenantUUID},
		TenantID:        tenantID,
	})
	if actor := identity.FromContext(ctx); actor.Valid() {
		ctx = identity.WithIdentity(ctx, actor.WithTenant(tenantIdentity))
	}
	return ctx
}

func smokeTestTemporalUIBaseURL(configTOML string) (string, error) {
	parsed, err := moduleloader.NewConfigFromTOML(configTOML, moduleloader.WithoutExternalPlaceholderResolution())
	if err != nil {
		return "", fmt.Errorf("parse tenant config for Temporal link: %w", err)
	}
	baseURL := strings.TrimSpace(parsed.Config().TemporalUIBaseURL)
	if err := validateBaseURL("temporal_ui_base_url", baseURL); err != nil {
		return "", err
	}
	return strings.TrimRight(baseURL, "/"), nil
}

func smokeTestTemporalEvidenceURL(baseURL string, execution SmokeTestWorkflowExecution) string {
	if baseURL == "" || execution.WorkflowID == "" || execution.RunID == "" {
		return ""
	}
	return fmt.Sprintf(
		"%s/workflows/%s/%s/history",
		baseURL,
		escapeTemporalWorkflowPathSegment(execution.WorkflowID),
		escapeTemporalWorkflowPathSegment(execution.RunID),
	)
}

func escapeTemporalWorkflowPathSegment(segment string) string {
	return strings.ReplaceAll(url.PathEscape(segment), ":", "%3A")
}

// respondWithEmptyRunResults handles the no-registered-tests branch of /run,
// returning the aggregate status so the wizard can advance.
func (s *Server) respondWithEmptyRunResults(w http.ResponseWriter, ctx context.Context, tenantUUID uuid.UUID, configID int64) {
	s.logger.Info("smoke test run: no tests registered for module", "tenant_uuid", tenantUUID, "config_id", configID)
	finalStatus, err := s.recomputeConfigStatus(ctx, tenantUUID, configID)
	if err != nil {
		s.logger.Error("recompute config status (no tests)", "error", err, "tenant_uuid", tenantUUID, "config_id", configID)
		http.Error(w, "Failed to recompute config status", http.StatusInternalServerError)
		return
	}
	writeJSON(w, smokeTestRunResponse{
		Results:                []smokeTestResultDTO{},
		ConfigValidationStatus: string(finalStatus),
	})
}

// handlePollSmokeTest fetches the terminal result from Temporal, upserts the
// row, and recomputes the aggregate. Idempotent for already-terminal rows.
func (s *Server) handlePollSmokeTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	tenantUUID, configID, ok := s.parseSmokeTestPath(w, r)
	if !ok {
		return
	}
	smokeTestID := strings.TrimSpace(r.PathValue("smokeTestID"))
	if smokeTestID == "" {
		http.Error(w, "smoke_test_id is required", http.StatusBadRequest)
		return
	}

	tenantRecord, cfg, targetOK := s.loadSmokeTestTarget(w, ctx, tenantUUID, configID)
	if !targetOK {
		return
	}

	test, registered := modules.GetSmokeTest(smokeTestID)
	if !registered {
		http.Error(w, fmt.Sprintf("unknown smoke test %q", smokeTestID), http.StatusBadRequest)
		return
	}
	interpret, pollable := smokeTestResultInterpreter(test)
	if !pollable {
		http.Error(w, fmt.Sprintf("smoke test %q is in-process; nothing to poll", smokeTestID), http.StatusBadRequest)
		return
	}

	existing, err := s.smokeStore.Get(ctx, tenantUUID.String(), configID, smokeTestID)
	if err != nil {
		if errors.Is(err, smoketeststore.ErrNotFound) {
			http.Error(w, "smoke test has not been dispatched; call /smoketest/run first", http.StatusConflict)
			return
		}
		s.logger.Error("load smoke test row", "error", err)
		http.Error(w, "Failed to load smoke test row", http.StatusInternalServerError)
		return
	}

	// Already terminal — return persisted state without re-querying Temporal.
	// Reuse cfg.ValidationStatus to avoid a second DB roundtrip.
	if isTerminalSmokeTestStatus(existing.Status) {
		dto, renderErr := rowToDTO(existing, test)
		if renderErr != nil {
			s.logger.Error("render terminal smoke test row", "error", renderErr, "smoke_test_id", smokeTestID)
			http.Error(w, "Failed to render smoke test result", http.StatusInternalServerError)
			return
		}
		writeJSON(w, smokeTestPollResponse{
			Result:                 dto,
			ConfigValidationStatus: string(cfg.ValidationStatus),
		})
		return
	}

	workflowID := smokeTestWorkflowID(configID, smokeTestID, existing.Attempt)
	var raw json.RawMessage
	// pollable==true guarantees test is a ScriptSmokeTest, so the assertion
	// holds; FunctionName names the query the dispatcher reads the result from.
	scriptTest := test.(modules.ScriptSmokeTest)
	pollCtx := smokeTestDispatchContext(ctx, tenantRecord.UUID, derefStr(tenantRecord.ID))
	wfErr, pollErr := s.dispatcher.GetResult(pollCtx, workflowID, scriptTest.FunctionName(), &raw)

	// Bounded wait elapsed with the workflow still running: echo the pending
	// row unchanged so the client re-polls.
	if errors.Is(pollErr, errSmokeTestStillRunning) {
		dto, renderErr := rowToDTO(existing, test)
		if renderErr != nil {
			s.logger.Error("render pending smoke test row", "error", renderErr, "smoke_test_id", smokeTestID)
			http.Error(w, "Failed to render smoke test result", http.StatusInternalServerError)
			return
		}
		writeJSON(w, smokeTestPollResponse{
			Result:                 dto,
			ConfigValidationStatus: string(cfg.ValidationStatus),
		})
		return
	}
	if pollErr != nil {
		s.logger.Error("poll smoke test workflow", "error", pollErr, "workflow_id", workflowID, "smoke_test_id", smokeTestID)
		http.Error(w, "Failed to poll smoke test workflow", http.StatusInternalServerError)
		return
	}

	var result modules.SmokeTestResult
	if wfErr != nil {
		result = workflowErrorResult(wfErr)
	} else {
		result = interpret(raw)
	}
	if applyErr := applyResultToRow(&existing, result); applyErr != nil {
		s.logger.Error("apply smoke test result to row", "error", applyErr)
		http.Error(w, "Failed to persist smoke test result", http.StatusInternalServerError)
		return
	}
	if upsertErr := s.smokeStore.Upsert(ctx, existing); upsertErr != nil {
		s.logger.Error("upsert smoke test row after poll", "error", upsertErr)
		http.Error(w, "Failed to persist smoke test result", http.StatusInternalServerError)
		return
	}

	finalStatus, recomputeErr := s.recomputeConfigStatus(ctx, tenantUUID, configID)
	if recomputeErr != nil {
		s.logger.Error("recompute config status after poll", "error", recomputeErr)
		http.Error(w, "Failed to recompute config status", http.StatusInternalServerError)
		return
	}

	dto, renderErr := rowToDTO(existing, test)
	if renderErr != nil {
		s.logger.Error("render polled smoke test row", "error", renderErr, "smoke_test_id", smokeTestID)
		http.Error(w, "Failed to render smoke test result", http.StatusInternalServerError)
		return
	}
	writeJSON(w, smokeTestPollResponse{
		Result:                 dto,
		ConfigValidationStatus: string(finalStatus),
	})
}

// smokeTestPollResponse is returned by /poll.
type smokeTestPollResponse struct {
	Result                 smokeTestResultDTO `json:"result"`
	ConfigValidationStatus string             `json:"config_validation_status"`
}

// smokeTestListResponse is returned by the list endpoint.
type smokeTestListResponse struct {
	Results                []smokeTestResultDTO `json:"results"`
	ConfigValidationStatus string               `json:"config_validation_status"`
}

// handleListSmokeTests returns all smoke-test results for a config, with
// synthetic "never_run" entries for tests not yet dispatched.
func (s *Server) handleListSmokeTests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	tenantUUID, configID, ok := s.parseSmokeTestPath(w, r)
	if !ok {
		return
	}

	_, cfg, ok := s.loadSmokeTestTarget(w, ctx, tenantUUID, configID)
	if !ok {
		return
	}

	results, err := s.assembleSmokeTestResults(ctx, tenantUUID, configID, cfg.ConfigTOML)
	if err != nil {
		s.logger.Error("assemble smoke test results", "error", err, "config_id", configID)
		http.Error(w, "Failed to assemble smoke test results", http.StatusInternalServerError)
		return
	}

	writeJSON(w, smokeTestListResponse{
		Results:                results,
		ConfigValidationStatus: string(cfg.ValidationStatus),
	})
}

// assembleSmokeTestResults is the shared result-set builder used by the
// GET /smoketest list endpoint and the tenant detail-page card. For each
// eligible smoke test (resolved from configTOML) it returns either the
// persisted row converted via rowToDTO or a synthetic never_run DTO when
// no row exists yet. Returns an empty slice when no smoke tests are
// registered for any module in the TOML — callers that want to hide an
// empty surface check len(results) == 0 themselves.
//
// Assumes s.smokeStore is non-nil; callers that wire the server without
// a smoke-test store gate on that before invoking.
func (s *Server) assembleSmokeTestResults(ctx context.Context, tenantUUID uuid.UUID, configID int64, configTOML string) ([]smokeTestResultDTO, error) {
	eligible, err := eligibleSmokeTests(configTOML)
	if err != nil {
		return nil, fmt.Errorf("resolve eligible smoke tests: %w", err)
	}

	rows, err := s.smokeStore.ListForConfig(ctx, tenantUUID.String(), configID)
	if err != nil {
		return nil, fmt.Errorf("list smoke test rows: %w", err)
	}
	rowByID := make(map[string]smoketeststore.SmokeTestRow, len(rows))
	for _, r := range rows {
		rowByID[r.WorkflowID] = r
	}

	results := make([]smokeTestResultDTO, 0, len(eligible))
	for _, t := range eligible {
		if row, ok := rowByID[t.ID()]; ok {
			dto, renderErr := rowToDTO(row, t)
			if renderErr != nil {
				return nil, fmt.Errorf("render smoke test %s: %w", t.ID(), renderErr)
			}
			results = append(results, dto)
			continue
		}
		results = append(results, smokeTestResultDTO{
			SmokeTestID: t.ID(),
			ModuleName:  t.ModuleName(),
			DisplayName: t.DisplayName(),
			Status:      neverRunStatus,
		})
	}
	return results, nil
}

// parseSmokeTestPath extracts (tenantUUID, configID) from the path, writing a
// 400 and returning ok=false on any parse error.
func (s *Server) parseSmokeTestPath(w http.ResponseWriter, r *http.Request) (uuid.UUID, int64, bool) {
	tenantUUID, err := uuid.Parse(r.PathValue("uuid"))
	if err != nil {
		http.Error(w, "Invalid tenant UUID", http.StatusBadRequest)
		return uuid.Nil, 0, false
	}
	configID, err := strconv.ParseInt(r.PathValue("configID"), 10, 64)
	if err != nil || configID <= 0 {
		http.Error(w, "Invalid config id", http.StatusBadRequest)
		return uuid.Nil, 0, false
	}
	return tenantUUID, configID, true
}

// loadSmokeTestTarget fetches the tenant and named config. Does not require
// status='configuring' since polling against an already-activated config is valid.
func (s *Server) loadSmokeTestTarget(w http.ResponseWriter, ctx context.Context, tenantUUID uuid.UUID, configID int64) (*tenantstore.Tenant, *tenantstore.TenantConfig, bool) {
	tenant, err := s.store.GetByUUID(ctx, tenantUUID)
	if errors.Is(err, tenantstore.ErrTenantNotFound) {
		http.Error(w, "Tenant not found", http.StatusNotFound)
		return nil, nil, false
	} else if err != nil {
		s.logger.Error("load tenant for smoke test", "error", err, "uuid", tenantUUID)
		http.Error(w, "Failed to load tenant", http.StatusInternalServerError)
		return nil, nil, false
	}
	cfg, err := s.store.GetConfigByID(ctx, tenantUUID, configID)
	if errors.Is(err, tenantstore.ErrConfigNotFound) {
		http.Error(w, fmt.Sprintf("config %d not found for tenant %s", configID, tenantUUID), http.StatusNotFound)
		return nil, nil, false
	} else if err != nil {
		s.logger.Error("load tenant config for smoke test", "error", err, "uuid", tenantUUID, "config_id", configID)
		http.Error(w, "Failed to load tenant config", http.StatusInternalServerError)
		return nil, nil, false
	}
	return tenant, cfg, true
}

// eligibleSmokeTests returns every registered smoke test whose module appears
// in the config TOML, in stable registration order.
func eligibleSmokeTests(configTOML string) ([]modules.SmokeTest, error) {
	parsed, err := moduleloader.NewConfigFromTOML(configTOML, moduleloader.WithoutExternalPlaceholderResolution())
	if err != nil {
		return nil, fmt.Errorf("parse tenant config TOML: %w", err)
	}
	moduleNames := parsed.GetModuleNames()
	seen := make(map[string]bool, len(moduleNames))
	var out []modules.SmokeTest
	for _, name := range moduleNames {
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, modules.ListSmokeTestsForModule(name)...)
	}
	return out, nil
}

// recomputeConfigStatus aggregates smoke-test rows into a config validation_status:
// any failed or errored → failed, any missing/pending → pending, all passed or skipped → validated.
// Promotion to active is /finalize's job; this function never calls SetActiveConfig.
func (s *Server) recomputeConfigStatus(ctx context.Context, tenantUUID uuid.UUID, configID int64) (tenantstore.ConfigValidationStatus, error) {
	target, err := s.store.GetConfigByID(ctx, tenantUUID, configID)
	if err != nil {
		return "", fmt.Errorf("get config %d for tenant %s: %w", configID, tenantUUID, err)
	}

	// Active configs were already aggregated at promotion time.
	if target.ValidationStatus == tenantstore.ConfigValidationActive {
		return target.ValidationStatus, nil
	}

	eligible, err := eligibleSmokeTests(target.ConfigTOML)
	if err != nil {
		return "", err
	}

	rows, err := s.smokeStore.ListForConfig(ctx, tenantUUID.String(), configID)
	if err != nil {
		return "", fmt.Errorf("list smoke test rows: %w", err)
	}
	rowByID := make(map[string]smoketeststore.SmokeTestRow, len(rows))
	for _, r := range rows {
		rowByID[r.WorkflowID] = r
	}

	var (
		anyPendingOrNew bool
		failedIDs       []string
		erroredIDs      []string
	)
	for _, t := range eligible {
		row, ok := rowByID[t.ID()]
		if !ok {
			anyPendingOrNew = true
			continue
		}
		switch row.Status {
		case string(modules.SmokeTestFailed):
			failedIDs = append(failedIDs, t.ID())
		case string(modules.SmokeTestError):
			erroredIDs = append(erroredIDs, t.ID())
		case string(modules.SmokeTestPending), "":
			anyPendingOrNew = true
		}
	}

	switch {
	case len(failedIDs) > 0 || len(erroredIDs) > 0:
		// An errored check never produced a verdict, so it blocks activation
		// like a failed one; the message keeps the two apart for the operator.
		var parts []string
		if len(failedIDs) > 0 {
			parts = append(parts, "smoke tests failed: "+strings.Join(failedIDs, ", "))
		}
		if len(erroredIDs) > 0 {
			parts = append(parts, "smoke tests could not run: "+strings.Join(erroredIDs, ", "))
		}
		msg := strings.Join(parts, "; ")
		if err := s.store.UpdateConfigValidation(ctx, configID, tenantstore.ConfigValidationFailed, &msg); err != nil {
			return "", fmt.Errorf("update config validation (failed): %w", err)
		}
		return tenantstore.ConfigValidationFailed, nil
	case anyPendingOrNew:
		if err := s.store.UpdateConfigValidation(ctx, configID, tenantstore.ConfigValidationPending, nil); err != nil {
			return "", fmt.Errorf("update config validation (pending): %w", err)
		}
		return tenantstore.ConfigValidationPending, nil
	default:
		if err := s.store.UpdateConfigValidation(ctx, configID, tenantstore.ConfigValidationValidated, nil); err != nil {
			return "", fmt.Errorf("update config validation (validated): %w", err)
		}
		return tenantstore.ConfigValidationValidated, nil
	}
}

// applyResultToRow writes a SmokeTestResult into a persistence row, including
// stringifying the status enum and marshaling Details.
func applyResultToRow(row *smoketeststore.SmokeTestRow, res modules.SmokeTestResult) error {
	row.Status = string(res.Status)
	row.Message = res.Message
	if len(res.Details) > 0 {
		raw, err := json.Marshal(res.Details)
		if err != nil {
			return fmt.Errorf("marshal smoke test details: %w", err)
		}
		row.DetailsJSON = raw
	}
	if res.EvidenceURL != "" {
		ev := res.EvidenceURL
		row.EvidenceURL = &ev
	}
	return nil
}

// applyResultToDTO mirrors applyResultToRow for the wire shape.
func applyResultToDTO(dto *smokeTestResultDTO, res modules.SmokeTestResult) {
	dto.Status = string(res.Status)
	dto.Message = res.Message
	dto.Details = res.Details
	dto.EvidenceURL = res.EvidenceURL
}

// rowToDTO renders a persisted row into the wire shape.
func rowToDTO(row smoketeststore.SmokeTestRow, test modules.SmokeTest) (smokeTestResultDTO, error) {
	dto := smokeTestResultDTO{
		SmokeTestID: row.WorkflowID,
		ModuleName:  row.ModuleName,
		Status:      row.Status,
		Message:     row.Message,
	}
	if test != nil {
		dto.DisplayName = test.DisplayName()
		dto.ModuleName = test.ModuleName() // prefer registry name over persisted (survives renames)
	}
	if row.EvidenceURL != nil {
		dto.EvidenceURL = *row.EvidenceURL
	}
	if len(row.DetailsJSON) > 0 {
		var details map[string]string
		if err := json.Unmarshal(row.DetailsJSON, &details); err != nil {
			return dto, fmt.Errorf("unmarshal smoke test details for %s: %w", row.WorkflowID, err)
		}
		dto.Details = details
	}
	return dto, nil
}

// writeJSON emits a 200 JSON response.
func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}
