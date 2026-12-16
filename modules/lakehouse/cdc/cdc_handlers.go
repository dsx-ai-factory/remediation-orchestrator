// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// cdc_handlers.go — the HTTP control surface (5 routes):
//   POST /lakehouse/cdc/start   → start the cdc-manager (bootstraps as needed)
//   POST /lakehouse/cdc/stop    → FULL teardown: cancel manager + consumers,
//                                   wait until stopped, drop slot + manifest
//                                   (Delta kept; publication/RIF are
//                                   clean-source's job). Restart = re-seed.
//   GET  /lakehouse/cdc/status  → workflow states + manifest
//   POST /lakehouse/cdc/prepare-source | /clean-source → footprint workflows
//
// There is deliberately no pause/resume and no separate cleanup: a halted
// pipeline with a live slot retains source WAL until the watchdog would drop
// the slot anyway, so a stop that leaves the slot behind only defers the same
// re-seed while risking the source (thread 0e722a4e, decision 2026-08-20).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

const (
	// cdcStopWaitMax bounds how long /stop waits for the cancelled workflows to
	// actually finish before failing closed (the slot is only dropped once
	// nothing that could re-attach it is running). Cancellation reaches the
	// consumers' long-poll activities via heartbeat, which takes ~90s in
	// practice — the bound covers that so one POST normally suffices; on
	// timeout (or a proxy cutting the request) the handler says so and a
	// re-POST resumes the teardown where it left off.
	cdcStopWaitMax      = 120 * time.Second
	cdcStopPollInterval = time.Second

	// pendingActivityFailureMax caps the last-failure text of a pending
	// activity on the status page (one line per activity).
	pendingActivityFailureMax = 300
)

func (mod *Service) registerCDCRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("POST /lakehouse/cdc/start", rbac.ScopeWorkflowOperate, mod.handleCDCStart)
	mux.HandleFunc("POST /lakehouse/cdc/stop", rbac.ScopeWorkflowOperate, mod.handleCDCStop)
	mux.HandleFunc("GET /lakehouse/cdc/status", rbac.ScopeWorkflowList, mod.handleCDCStatus)
	mux.HandleFunc("POST /lakehouse/cdc/prepare-source", rbac.ScopeWorkflowOperate, mod.handleCDCPrepareSource)
	mux.HandleFunc("POST /lakehouse/cdc/clean-source", rbac.ScopeWorkflowOperate, mod.handleCDCCleanSource)
	mux.HandleFunc("POST /lakehouse/cdc/repair", rbac.ScopeWorkflowOperate, mod.handleCDCRepair) // cdc_repair_workflow.go
}

// cdcWorkflowRunning reports whether the given fixed-ID workflow is currently
// RUNNING. A not-found workflow is definitively not running; any OTHER Describe
// error is returned so guards fail CLOSED (a transient Temporal RPC failure
// must not let cleanup proceed against possibly-running workflows).
func cdcWorkflowRunning(ctx context.Context, rt temporalutil.TemporalRuntimeContext, id string) (bool, error) {
	resp, err := rt.Client.DescribeWorkflowExecution(ctx, id, "")
	if err != nil {
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			return false, nil
		}
		return false, err
	}
	return resp.GetWorkflowExecutionInfo().GetStatus() == enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING, nil
}

// cdcWorkflowPhysicalID resolves the physical Temporal workflow ID of a CDC
// workflow from an HTTP request context. Every CDC workflow — the manager, its
// stager/applier children, and the two source-footprint workflows — is
// dynamically loaded, so on a multitenant umbrella it must be dispatched with
// tenant context or its activities fail closed at tenant resolution (guard
// 07a6ff476), and its ID must be tenant-scoped or two tenants' pipelines would
// share (and cancel) each other's workers. The tenant workflow executor threads
// the request's resolved tenant and yields a physical ID that is tenant-scoped
// in multitenant mode and unchanged in single-tenant mode, so start, status,
// and teardown all agree on the same ID. The manager resolves its children's
// IDs through the same executor from inside the workflow (cdc_manager.go), so
// the IDs the control surface addresses are the IDs the manager started.
func (mod *Service) cdcWorkflowPhysicalID(ctx context.Context, logicalID string) (string, error) {
	return mod.tenantExecutor.ResolveID(ctx, workflowexec.LogicalID(logicalID))
}

// cdcPipelineLogicalIDs are the logical IDs of the three workflows that make
// up a running pipeline, consumers first: /stop cancels them in this order and
// the footprint handlers require all of them stopped.
var cdcPipelineLogicalIDs = []string{cdcStagerWorkflowID, cdcApplierWorkflowID, cdcManagerWorkflowID}

// cdcPipelinePhysicalIDs resolves cdcPipelineLogicalIDs under the request's
// tenant. All three are tenant-scoped in multitenant mode — the stager and
// applier are the manager's children and carry its tenant — so a request can
// only ever see, stop, or wait for its own tenant's pipeline.
func (mod *Service) cdcPipelinePhysicalIDs(ctx context.Context) ([]string, error) {
	ids := make([]string, 0, len(cdcPipelineLogicalIDs))
	for _, logicalID := range cdcPipelineLogicalIDs {
		id, err := mod.cdcWorkflowPhysicalID(ctx, logicalID)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// requireStoppedPipeline rejects the request unless the manager AND both
// consumers are stopped (fail closed on Describe errors). No signals, no
// pausing: destructive operations only proceed against a fully-stopped
// pipeline — anything else is a 409 telling the operator to POST /stop first
// (thread 0e722a4e). On failure it writes the HTTP error and returns ok=false.
func (mod *Service) requireStoppedPipeline(w http.ResponseWriter, r *http.Request, conflictHint string) (temporalutil.TemporalRuntimeContext, bool) {
	rt, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context())
	if !ok {
		http.Error(w, "temporal dispatch context missing", http.StatusInternalServerError)
		return rt, false
	}
	ids, err := mod.cdcPipelinePhysicalIDs(r.Context())
	if err != nil {
		http.Error(w, "resolve pipeline workflow ids: "+err.Error(), http.StatusInternalServerError)
		return rt, false
	}
	for _, id := range ids {
		running, werr := cdcWorkflowRunning(r.Context(), rt, id)
		if werr != nil {
			http.Error(w, "cannot verify workflow state for "+id+": "+werr.Error(), http.StatusServiceUnavailable)
			return rt, false
		}
		if running {
			http.Error(w, conflictHint+": "+id+" is running", http.StatusConflict)
			return rt, false
		}
	}
	return rt, true
}

// handleCDCPrepareSource / handleCDCCleanSource start the one-shot source-
// footprint workflows (cdc_prepare.go). The whole pipeline (manager included)
// must be stopped — footprint changes under a live stream or a mid-bootstrap
// manager corrupt it; the activity additionally refuses while a manifest or
// slot exists. In the runbook these always follow POST /stop, which leaves
// exactly that state behind.
func (mod *Service) handleCDCPrepareSource(w http.ResponseWriter, r *http.Request) {
	mod.startSourceFootprintWorkflow(w, r, cdcPrepareSourceWorkflowID, CDCPrepareSourceWorkflowName)
}

func (mod *Service) handleCDCCleanSource(w http.ResponseWriter, r *http.Request) {
	mod.startSourceFootprintWorkflow(w, r, cdcCleanSourceWorkflowID, CDCCleanSourceWorkflowName)
}

func (mod *Service) startSourceFootprintWorkflow(w http.ResponseWriter, r *http.Request, id, name string) {
	if !mod.cfg.CDCEnabled {
		http.Error(w, "cdc is not enabled (set cdc_enabled)", http.StatusBadRequest)
		return
	}
	rt, ok := mod.requireStoppedPipeline(w, r, "stop the pipeline first (POST /lakehouse/cdc/stop)")
	if !ok {
		return
	}
	we, err := mod.tenantExecutor.Execute(r.Context(), rt.Client,
		workflowexec.TenantStartRequest{ID: workflowexec.LogicalID(id), Options: client.StartWorkflowOptions{TaskQueue: rt.TaskQueue}},
		name)
	if err != nil {
		http.Error(w, "start "+id+": "+err.Error(), http.StatusConflict)
		return
	}
	fmt.Fprintf(w, "%s started: workflow_id=%s run_id=%s (watch GET /lakehouse/cdc/status)\n", id, we.GetID(), we.GetRunID())
}

// handleCDCStart starts the cdc-manager reconciler (fixed workflow ID; a
// second start against a running manager is a no-op). Everything else (slot,
// RO-replay wait, seed, children, watching, seed resume) is the manager's job.
func (mod *Service) handleCDCStart(w http.ResponseWriter, r *http.Request) {
	if !mod.cfg.CDCEnabled {
		http.Error(w, "cdc is not enabled (set cdc_enabled)", http.StatusBadRequest)
		return
	}
	rt, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context())
	if !ok {
		http.Error(w, "temporal dispatch context missing", http.StatusInternalServerError)
		return
	}
	we, err := mod.tenantExecutor.Execute(r.Context(), rt.Client,
		workflowexec.TenantStartRequest{ID: workflowexec.LogicalID(cdcManagerWorkflowID), Options: client.StartWorkflowOptions{TaskQueue: rt.TaskQueue}},
		CDCManagerWorkflowName, cdcManagerInput{})
	if err != nil {
		var already *serviceerror.WorkflowExecutionAlreadyStarted
		if errors.As(err, &already) {
			// Report the physical (tenant-scoped) id, matching the success path
			// below; fall back to the logical label if resolution fails.
			runningID := cdcManagerWorkflowID
			if physical, rerr := mod.cdcWorkflowPhysicalID(r.Context(), cdcManagerWorkflowID); rerr == nil {
				runningID = physical
			}
			fmt.Fprintf(w, "cdc manager already running: workflow_id=%s\n", runningID)
			return
		}
		http.Error(w, "start cdc-manager: "+err.Error(), http.StatusInternalServerError)
		return
	}
	mod.logger.Info("cdc manager running", slog.String("workflow_id", we.GetID()), slog.String("run_id", we.GetRunID()))
	fmt.Fprintf(w, "cdc manager running: workflow_id=%s run_id=%s\n", we.GetID(), we.GetRunID())
}

// handleCDCStop is the FULL teardown: cancel the consumers and the manager,
// wait (bounded) until all three fixed-ID workflows are actually stopped, then
// drop the replication slot and remove the run manifest. A stopped pipeline
// holds no source-side state — nothing retains WAL, nothing needs watching.
// Restart (POST /start) is a fresh bootstrap + full re-seed by design; there
// is deliberately no pause/resume (thread 0e722a4e, decision 2026-08-20).
// Idempotent — safe to re-POST after a partial failure.
func (mod *Service) handleCDCStop(w http.ResponseWriter, r *http.Request) {
	// Gated on cdc_enabled like every other CDC route (decision 2026-08-25,
	// review 51fefb20): the runbook contract is POST /stop BEFORE setting
	// cdc_enabled=false. Disabling with leftovers behind is an operator error
	// whose remediation is re-enable → /stop → disable, with the source's
	// max_slot_wal_keep_size (L1, a deployment gate) bounding the interim.
	if !mod.cfg.CDCEnabled {
		http.Error(w, "cdc is not enabled (set cdc_enabled) — teardown must run BEFORE disabling; to reap leftovers: re-enable, POST /stop, disable", http.StatusBadRequest)
		return
	}
	rt, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context())
	if !ok {
		http.Error(w, "temporal dispatch context missing", http.StatusInternalServerError)
		return
	}
	pipelineIDs, err := mod.cdcPipelinePhysicalIDs(r.Context())
	if err != nil {
		http.Error(w, "resolve pipeline workflow ids: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var cancelled []string
	for _, id := range pipelineIDs {
		err := rt.Client.CancelWorkflow(r.Context(), id, "")
		if err == nil {
			cancelled = append(cancelled, id)
			continue
		}
		var notFound *serviceerror.NotFound
		if !errors.As(err, &notFound) {
			// Not fatal for an idempotent teardown: the wait below is the real
			// gate — a workflow the cancel didn't reach is still RUNNING there
			// and fails this request closed.
			mod.logger.Warn("cdc stop: cancel request failed",
				slog.String("workflow", id), slog.Any("err", err))
		}
	}
	// The slot is dropped only once nothing that could re-attach or advance it
	// is running: cancellation is asynchronous, and a live stager's walsender
	// racing the drop would resurrect retention on a slot we just reported gone.
	deadline := time.Now().Add(cdcStopWaitMax)
	for {
		var still []string
		for _, id := range pipelineIDs {
			running, werr := cdcWorkflowRunning(r.Context(), rt, id)
			if werr != nil {
				http.Error(w, "cannot verify workflow state for "+id+": "+werr.Error(), http.StatusServiceUnavailable)
				return
			}
			if running {
				still = append(still, id)
			}
		}
		if len(still) == 0 {
			break
		}
		if time.Now().After(deadline) {
			http.Error(w, fmt.Sprintf("cdc workflows still stopping: %v — slot NOT dropped; re-POST /lakehouse/cdc/stop", still), http.StatusConflict)
			return
		}
		select {
		case <-r.Context().Done():
			http.Error(w, "request cancelled while waiting for workflows to stop — slot NOT dropped; re-POST /lakehouse/cdc/stop", http.StatusServiceUnavailable)
			return
		case <-time.After(cdcStopPollInterval):
		}
	}
	// The slot lives on the CDC SOURCE, which is not necessarily Remediation Orchestrator's own
	// database (mod.pool) — with a split source, dropping via mod.pool would
	// vacuously "succeed" on the wrong DB and leave the real slot retaining
	// WAL. Found by the split-source e2e (source = a separate local PG).
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	srcPool, perr := ctrl.srcQueryPool(r.Context())
	if perr != nil {
		http.Error(w, "source pool: "+perr.Error(), http.StatusInternalServerError)
		return
	}
	defer srcPool.Close()
	slotDropped, cleanupErr := cleanupCDC(r.Context(), srcPool, mod.cfg.CDCSlotName, mod.logger)
	// Remove the run manifest ONLY once the slot is really gone: deleting it
	// next to a surviving slot would orphan a WAL-retaining slot that nothing
	// can re-attach to. A FAILED delete must be surfaced, not swallowed — a
	// surviving SeedComplete manifest makes the next /start take the
	// stop-on-slot-loss branch and complete without bootstrapping.
	manifestRemoved := false
	if slotDropped {
		// Per-request store, closed here — no Service-level sharing (de8aa7eb).
		if cs, cerr := newCDCStore(r.Context(), mod.cfg); cerr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("open state store for manifest removal: %w", cerr))
		} else {
			if derr := cs.deleteState(r.Context(), cdcManifestFile); derr != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("remove manifest: %w", derr))
			} else {
				manifestRemoved = true
			}
			_ = cs.close()
		}
	}
	if cleanupErr != nil {
		fmt.Fprintf(w, "stopped (workflows cancelled: %v) with warnings (slot dropped=%v manifest removed=%v): %v — re-POST /lakehouse/cdc/stop to retry the teardown\n",
			cancelled, slotDropped, manifestRemoved, cleanupErr)
		return
	}
	fmt.Fprintf(w, "stopped: workflows cancelled %v; dropped slot %s + manifest (publication/replica identity are deployment-scoped — POST /lakehouse/cdc/clean-source; Delta kept). POST /lakehouse/cdc/start re-seeds.\n",
		cancelled, mod.cfg.CDCSlotName)
}

func (mod *Service) handleCDCStatus(w http.ResponseWriter, r *http.Request) {
	fmt.Fprintf(w, "cdc_enabled=%v all_tables=%v\n", mod.cfg.CDCEnabled, mod.cfg.CDCAllTables)
	rt, ok := temporalutil.WorkflowDispatchContextFromContext(r.Context())
	if ok {
		// label is the fixed logical ID (stable output); the physical ID used to
		// look the workflow up is resolved under the request's tenant for every
		// CDC workflow, the manager's stager/applier children included.
		labels := []string{cdcManagerWorkflowID, cdcStagerWorkflowID, cdcApplierWorkflowID, cdcPrepareSourceWorkflowID, cdcCleanSourceWorkflowID}
		for _, label := range labels {
			id, idErr := mod.cdcWorkflowPhysicalID(r.Context(), label)
			if idErr != nil {
				fmt.Fprintf(w, "resolve workflow ids: %v\n", idErr)
				return
			}
			var status string
			var activities []string
			resp, err := rt.Client.DescribeWorkflowExecution(r.Context(), id, "")
			var notFound *serviceerror.NotFound
			switch {
			case err == nil:
				status = resp.GetWorkflowExecutionInfo().GetStatus().String()
				for _, pa := range resp.GetPendingActivities() {
					var heartbeat time.Time
					if ts := pa.GetLastHeartbeatTime(); ts != nil {
						heartbeat = ts.AsTime()
					}
					activities = append(activities, pendingActivityLine(label, pa.GetActivityType().GetName(),
						pa.GetAttempt(), pa.GetState().String(), heartbeat, pa.GetLastFailure().GetMessage()))
				}
			case errors.As(err, &notFound):
				status = "NotFound"
			default:
				status = "Unknown(" + err.Error() + ")"
			}
			fmt.Fprintf(w, "%s=%s\n", label, status)
			for _, line := range activities {
				fmt.Fprintln(w, line)
			}
		}
	}
	if m, _ := mod.cdcManifest(r.Context()); m != nil {
		fmt.Fprintf(w, "manifest: run_id=%s C=%s seed_complete=%v\n",
			m.RunID, m.ConsistentLSN, m.SeedComplete)
	}
}

// pendingActivityLine renders one pending activity of a CDC workflow for the
// status page: `<label>.activity=<type> attempt=<n> state=<state>
// last_heartbeat=<RFC3339|-> last_failure=<message|->`. A retrying activity
// is how a stalled pipeline shows up (the applier re-running the same batch,
// the stager unable to reach the source) and the last failure says why, so
// an operator or a program reading this page sees it without Temporal
// access. The failure text is flattened to one line and capped.
func pendingActivityLine(label, activityType string, attempt int32, state string, lastHeartbeat time.Time, lastFailure string) string {
	heartbeat := "-"
	if !lastHeartbeat.IsZero() {
		heartbeat = lastHeartbeat.UTC().Format(time.RFC3339)
	}
	failure := "-"
	if lastFailure != "" {
		failure = strings.Join(strings.Fields(lastFailure), " ")
		if r := []rune(failure); len(r) > pendingActivityFailureMax {
			failure = string(r[:pendingActivityFailureMax]) + "..."
		}
	}
	return fmt.Sprintf("%s.activity=%s attempt=%d state=%s last_heartbeat=%s last_failure=%s",
		label, activityType, attempt, state, heartbeat, failure)
}
