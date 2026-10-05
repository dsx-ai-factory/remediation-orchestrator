// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package tenantreaper periodically soft-deletes onboarding tenants that were
// left in the configuring state and have had no updates for longer than the
// staleness window. These are wizard sessions a user started but never
// finalized or discarded; without cleanup they accumulate indefinitely.
package tenantreaper

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

// TenantStore is the narrow store surface the reaper needs. It is declared
// here (at point of use) rather than widening tenantstore.TenantStore, so
// unrelated consumers and their fakes are not forced to implement a
// reaper-only operation. *tenantstore.PgxTenantStore satisfies it.
type TenantStore interface {
	// DeleteStaleByStatus atomically soft-deletes tenants in the given status
	// whose updated_at — the activity clock every wizard save refreshes via
	// CreateConfig — is older than olderThan, returning the deleted UUIDs.
	DeleteStaleByStatus(ctx context.Context, status tenantstore.TenantStatus, olderThan time.Duration) ([]uuid.UUID, error)
}

const (
	// ScheduleID identifies the Temporal schedule that triggers the reaper.
	ScheduleID = "tenantreaper_cleanup_stale_configuring"

	workflowName = "tenantreaper/cleanup_stale_configuring_tenants"

	// DefaultStaleAfter is how long a tenant may sit in configuring with no
	// updates before it becomes eligible for cleanup.
	DefaultStaleAfter = 14 * 24 * time.Hour
	// DefaultInterval is how often the reaper runs.
	DefaultInterval = 24 * time.Hour
)

type reaperActivities struct {
	tenantStore TenantStore
	staleAfter  time.Duration
	logger      *slog.Logger
}

type (
	reapArgs   struct{}
	reapResult struct {
		DeletedUUIDs []string `json:"deleted_uuids"`
	}
)

// reapStaleConfiguringTenants soft-deletes configuring tenants with no
// activity inside the staleness window. Staleness, status, and the delete are
// one atomic store operation, so a tenant that gains fresh wizard activity or
// gets finalized concurrently is skipped rather than clobbered. An error
// aborts the activity so Temporal's retry policy re-runs it; the operation is
// idempotent, so retrying is safe.
func (a *reaperActivities) reapStaleConfiguringTenants(ctx context.Context, _ reapArgs) (*reapResult, error) {
	deleted, err := a.tenantStore.DeleteStaleByStatus(ctx, tenantstore.TenantStatusConfiguring, a.staleAfter)
	if err != nil {
		return nil, fmt.Errorf("couldn't reap stale configuring tenants: %w", err)
	}

	result := &reapResult{}
	for _, u := range deleted {
		result.DeletedUUIDs = append(result.DeletedUUIDs, u.String())
	}

	if len(result.DeletedUUIDs) > 0 {
		a.logger.Info("reaped stale configuring tenants",
			"deleted", len(result.DeletedUUIDs),
			"stale_after", a.staleAfter)
	}
	return result, nil
}

// Reaper holds the registered activity and the schedule interval.
type Reaper struct {
	reapFn   temporalutil.ExecuteActivityFunc[reapArgs, reapResult]
	interval time.Duration
}

func (r *Reaper) cleanupWorkflow(wctx workflow.Context) (*reapResult, error) {
	return r.reapFn(wctx, reapArgs{}).Get(wctx)
}

// Register registers the cleanup workflow and activity on the worker. A
// non-positive staleAfter or interval falls back to the package defaults.
func Register(w worker.Worker, ts TenantStore, logger *slog.Logger, staleAfter, interval time.Duration) *Reaper {
	if staleAfter <= 0 {
		staleAfter = DefaultStaleAfter
	}
	if interval <= 0 {
		interval = DefaultInterval
	}

	a := &reaperActivities{tenantStore: ts, staleAfter: staleAfter, logger: logger}
	r := &Reaper{interval: interval}
	r.reapFn = temporalutil.RegisterActivity(w, "tenantreaper", "reap_stale_configuring_tenants", a.reapStaleConfiguringTenants, temporalutil.DefaultSlowTimeout)
	w.RegisterWorkflow(workflowName, r.cleanupWorkflow)
	return r
}

// ScheduleRequest returns the explicit global schedule request for the reaper.
func (r *Reaper) ScheduleRequest(taskQueue string) workflowexec.GlobalScheduleRequest {
	return workflowexec.GlobalScheduleRequest{
		ID:       ScheduleID,
		ActionID: ScheduleID,
		Options: client.ScheduleOptions{
			Spec: client.ScheduleSpec{
				Intervals: []client.ScheduleIntervalSpec{{Every: r.interval}},
				Jitter:    time.Hour,
			},
			Action: &client.ScheduleWorkflowAction{
				Workflow:  workflowName,
				TaskQueue: taskQueue,
			},
		},
	}
}
