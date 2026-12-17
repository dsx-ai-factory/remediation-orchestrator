// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cdc

// service.go — the CDC Service: owns the Temporal activity/workflow handles and
// shared state, registers them on the worker, and exposes the HTTP control
// surface. This is the CDC half of what used to be datainsight.Module; the CDC
// activity/workflow/handler methods hang on *Service (see the cdc_*.go files).

import (
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// Service holds the CDC Temporal handles (registered when cdc_enabled) and
type Service struct {
	w      worker.Worker
	logger *slog.Logger
	pool   *pgxpool.Pool
	cfg    *ModuleConfig

	// metrics holds the pipeline's health metrics (cdc_metrics.go). It is nil when
	// cdc is disabled or the registration failed: every recorder is nil-safe.
	metrics *cdcMetrics

	// tenantExecutor dispatches (and addresses) every CDC workflow under its
	// tenant: the control workflows from the request's tenant (cdc_handlers.go)
	// and the manager's stager/applier children from the manager's own workflow
	// context (cdc_manager.go). The workflows are dynamically loaded, so on a
	// multitenant umbrella they must carry tenant context or their activities
	// fail closed at tenant resolution (guard 07a6ff476), and their physical IDs
	// must be tenant-scoped so tenants cannot attach to or cancel each other's
	// pipeline workers; the executor threads that context and keeps the IDs
	// consistent between start, status, teardown, and in-workflow cancel.
	tenantExecutor *workflowexec.TenantExecutor

	cdcSeedFn              temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcViewsFn             temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcStagerFn            temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcApplierFn           temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcWatchdogTickFn      temporalutil.ExecuteActivityFunc[cdcWatchdogTickArgs, cdcWatchdogTickResult]
	cdcProbeFn             temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcProbeResult]
	cdcPrepareEnvFn        temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcCreateSlotFn        temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcSlotRecordResult]
	cdcWaitReplicaReplayFn temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcDropSlotFn          temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcPrepareSourceFn     temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcCleanSourceFn       temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]
	cdcRepairBeginFn       temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcRepairBeginResult]
	cdcRepairCleanupFn     temporalutil.ExecuteActivityFunc[cdcNoArgs, cdcNoResult]

	// script holds the Starlark surface's activities (starlark.go); nil unless cdc_script_api_enabled.
	script *cdcScriptFns
}

// NewService builds the CDC service and registers its activities + workflows on
// the worker (only when cdc_enabled). Registration only — nothing starts until
// POST /lakehouse/cdc/start starts the cdc-manager (the
// constructorcheck linter forbids goroutines / DB access in a module
// constructor; Temporal gives restart-durable execution instead).
func NewService(cfg *ModuleConfig, w worker.Worker, pool *pgxpool.Pool, logger *slog.Logger, tenantExecutor *workflowexec.TenantExecutor) *Service {
	mod := &Service{
		w:              w,
		logger:         logger,
		pool:           pool,
		cfg:            cfg,
		tenantExecutor: tenantExecutor,
	}

	if !cfg.CDCEnabled {
		return mod
	}
	cm, merr := newCDCMetrics(otel.GetMeterProvider().Meter(cdcMeterName))
	if merr != nil {
		logger.Warn("lakehouse cdc: metrics unavailable, the pipeline runs without them", slog.Any("err", merr))
	}
	mod.metrics = cm

	mod.cdcSeedFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_seed", mod.cdcSeedActivity,
		temporalutil.Timeout{StartToClose: 6 * time.Hour, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcViewsFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_views", mod.cdcViewsActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
	)
	mod.cdcStagerFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_stager_run", mod.cdcStagerActivity,
		temporalutil.Timeout{StartToClose: 24 * time.Hour, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcActivityRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcApplierFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_applier_run", mod.cdcApplierActivity,
		temporalutil.Timeout{StartToClose: 24 * time.Hour, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcActivityRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcWatchdogTickFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_watchdog_tick", mod.cdcWatchdogTickActivity,
		temporalutil.Timeout{StartToClose: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcActivityRetryPolicy),
	)
	mod.cdcProbeFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_probe", mod.cdcProbeActivity,
		temporalutil.Timeout{StartToClose: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcActivityRetryPolicy),
	)
	mod.cdcPrepareEnvFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_prepare_env", mod.cdcPrepareEnvActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcCreateSlotFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_create_slot", mod.cdcCreateSlotActivity,
		temporalutil.Timeout{StartToClose: 5 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcWaitReplicaReplayFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_wait_replica_replay", mod.cdcWaitReplicaReplayActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
	)
	mod.cdcDropSlotFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_drop_slot", mod.cdcDropSlotActivity,
		temporalutil.Timeout{StartToClose: 5 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
		cdcWaitForCancellation,
	)
	mod.cdcPrepareSourceFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_prepare_source", mod.cdcPrepareSourceActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
	)
	mod.cdcCleanSourceFn = temporalutil.RegisterActivity(
		w, "lakehouse", "cdc_clean_source", mod.cdcCleanSourceActivity,
		temporalutil.Timeout{StartToClose: 30 * time.Minute, HeartbeatTimeout: 2 * time.Minute},
		temporalutil.WithActivityRetryPolicy(cdcBootstrapRetryPolicy),
	)
	w.RegisterWorkflow(CDCPrepareSourceWorkflowName, mod.cdcPrepareSourceWorkflow)
	w.RegisterWorkflow(CDCCleanSourceWorkflowName, mod.cdcCleanSourceWorkflow)
	w.RegisterWorkflow(CDCManagerWorkflowName, mod.cdcManagerWorkflow)
	w.RegisterWorkflow(CDCStagerWorkflowName, mod.cdcStagerWorkflow)
	w.RegisterWorkflow(CDCApplierWorkflowName, mod.cdcApplierWorkflow)
	mod.registerCDCRepair(w) // cdc_repair_workflow.go: the repair workflow + its two activities

	if cfg.CDCScriptAPIEnabled {
		mod.registerScriptActivities(w)
	}
	return mod
}

// RegisterAuthorizedRoutes wires the CDC HTTP control surface (start/stop/
// status/prepare-source/clean-source) with scope authorization.
// Exported so the lakehouse module wrapper can delegate to it.
func (mod *Service) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mod.registerCDCRoutes(mux)
}
