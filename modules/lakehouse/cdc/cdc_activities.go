// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cdc

// cdc_activities.go — the activity bodies behind cdc_workflows.go. Each
// activity is self-contained: it reads module config + the S3-store manifest
// (and opens its own DB pools), so it can run after any worker restart with no
// in-memory context. Long-running activities heartbeat on a timer so worker
// death is detected (heartbeat timeout → retry on another worker) and
// workflow cancellation propagates into the activity ctx.
//
// All pipeline state lives in the object-store bucket (cdc_store.go), so the
// stager and applier activities can run on any pod Temporal schedules them on —
// SizeBytes is a live LIST, not an in-process counter. Store clients are owned
// by exactly one activity each (controller-scoped, closed on activity exit;
// review de8aa7eb) — there is deliberately NO Service-level sharing, because
// the static loader registers one Service for every activity in the process.

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/activity"
)

const cdcActivityHeartbeatEvery = 20 * time.Second

// startActivityHeartbeat emits heartbeats on a timer until the returned stop
// func is called. Heartbeating also delivers workflow cancellation into ctx.
func startActivityHeartbeat(ctx context.Context) func() {
	hctx, cancel := context.WithCancel(ctx)
	go func() {
		t := time.NewTicker(cdcActivityHeartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-hctx.Done():
				return
			case <-t.C:
				activity.RecordHeartbeat(ctx)
			}
		}
	}()
	return cancel
}

// cdcManifest reads the manifest via a short-lived store owned by THIS call.
// Deliberately no Service-level client sharing (review de8aa7eb): the static
// loader registers ONE Service instance for every activity, so a shared
// handle closed by one activity's defer would kill the backend client under a
// long-running consumer. Every store's lifetime is owned by exactly one
// caller: this function, a controller (ctrl.close()), or a handler.
func (mod *Service) cdcManifest(ctx context.Context) (*cdcManifest, error) {
	cs, err := newCDCStore(ctx, mod.cfg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = cs.close() }()
	return readManifest(ctx, cs)
}

func (mod *Service) cdcSeedActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.bootstrapSeed(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

func (mod *Service) cdcViewsActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.bootstrapViews(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

func (mod *Service) cdcStagerActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.stagerRun(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

func (mod *Service) cdcApplierActivity(ctx context.Context, _ cdcNoArgs) (*cdcNoResult, error) {
	stop := startActivityHeartbeat(ctx)
	defer stop()
	ctrl := newCDCController(mod.cfg, mod.pool, mod.logger)
	defer ctrl.close()
	if err := ctrl.applierRun(ctx); err != nil {
		return nil, err
	}
	return &cdcNoResult{}, nil
}

// cdcQueryPool opens a query pool on the CDC source for ONE activity
// execution; the caller must Close it (same pattern as
// cdcWaitReplicaReplayActivity). Deliberately per-call, NOT cached on the
// Service: under the dynamic module loader a fresh Service is constructed for
// EVERY activity dispatch, so a Service-cached pool would be created on each
// 30s probe/watchdog tick and never closed — a steady connection + goroutine
// leak on multitenant deployments (the static loader's process-lifetime
// Service masked this in local dev). One dial per tick is cheap.
func (mod *Service) cdcQueryPool(ctx context.Context) (*pgxpool.Pool, error) {
	if err := validateReplicationDSN(mod.cfg.CDCReplicationConnString, mod.cfg.CDCAllowedSourceHosts); err != nil {
		return nil, fmt.Errorf("replication DSN guardrail: %w", err)
	}
	return pgxpool.New(ctx, queryDSN(mod.cfg.CDCReplicationConnString))
}

// cdcWatchdogTickActivity runs one watchdog poll: observe the slot, decide,
// act (log / drop). State is carried by the workflow between ticks.
func (mod *Service) cdcWatchdogTickActivity(ctx context.Context, args cdcWatchdogTickArgs) (*cdcWatchdogTickResult, error) {
	pool, err := mod.cdcQueryPool(ctx)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	wd := &cdcWatchdog{
		connString: queryDSN(mod.cfg.CDCReplicationConnString),
		slotName:   mod.cfg.CDCSlotName,
		budget:     mod.cfg.CDCSlotBudgetBytes,
		maxIdle:    time.Duration(mod.cfg.CDCSlotMaxIdleSeconds) * time.Second,
		logger:     mod.logger,
	}
	next, err := wd.tick(ctx, pool, args.State)
	if err != nil {
		return nil, fmt.Errorf("watchdog tick: %w", err)
	}
	if mod.cfg.CDCRepairEnabled {
		mod.refreshXidWatermark(ctx, pool, wd) // best-effort under its own deadline; logs and swallows (cdc_repair.go)
	}
	return &cdcWatchdogTickResult{State: next}, nil
}
