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

// cdc_workflows.go — the two eternal consumer workflows plus the shared
// Temporal plumbing. Orchestration lives in cdc_manager.go (the reconciler
// that bootstraps, watches, resumes incomplete seeds, and stops on slot loss).
//
//   cdc-stager / cdc-applier (eternal, fixed logical workflow IDs that the
//     tenant workflow executor scopes per tenant on a multitenant umbrella, so
//     each tenant's manager owns its own pair): supervisor loops
//     over long-running heartbeating activities. The activity waits until the
//     manifest + slot are attachable (activity retries are the wait), then
//     streams/applies until cancelled. Worker death → heartbeat timeout →
//     retry on another worker: restarts and pod failover are automatic.
//
// Fencing is deliberately "natural" for now: Postgres allows one active
// consumer per slot (a duplicate stager fails to attach), the applier is
// idempotent (dedup views), and the fixed per-tenant workflow IDs reject
// duplicate runs.
// Epoch/generation fencing is deferred.
//
// Durability ≠ availability: workflow state survives any Remediation Orchestrator restart or
// pod failover, but nothing executes while all workers are down — the
// source's max_slot_wal_keep_size remains the floor under everything.

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	CDCStagerWorkflowName  = "lakehouse/cdc_stager"
	CDCApplierWorkflowName = "lakehouse/cdc_applier"

	cdcStagerWorkflowID  = "cdc-stager"
	cdcApplierWorkflowID = "cdc-applier"

	cdcSupervisorBackoff = 10 * time.Second
)

// cdcActivityRetryPolicy retries forever with a capped backoff — for the
// eternal stager/applier activities the retry IS the reconnect /
// wait-for-manifest loop.
var cdcActivityRetryPolicy = &temporal.RetryPolicy{
	InitialInterval:    5 * time.Second,
	BackoffCoefficient: 2.0,
	MaximumInterval:    time.Minute,
}

// cdcBootstrapRetryPolicy bounds the bootstrap-phase activities: a
// deterministic failure (bad config, gone Databricks schema) must FAIL the
// attempt visibly rather than mutate the source every minute forever.
// Transient blips still get absorbed by the early attempts.
var cdcBootstrapRetryPolicy = &temporal.RetryPolicy{
	InitialInterval:    5 * time.Second,
	BackoffCoefficient: 2.0,
	MaximumInterval:    time.Minute,
	MaximumAttempts:    8,
}

// cdcWaitForCancellation makes the supervisor workflow's future block until
// the activity has actually exited on cancel. Without it the workflow shows
// closed while the 24h activity (and its walsender) lives on for up to a
// heartbeat round-trip (~60-80s) — long enough for a fast stop→cleanup
// sequence to pass the "no running workflows" guard against a still-attached
// slot.
func cdcWaitForCancellation(o *workflow.ActivityOptions) { o.WaitForCancellation = true }

// cdcNoArgs / cdcNoResult are empty payloads for activities that read
// everything they need from module config + the S3-store manifest.
type (
	cdcNoArgs   struct{}
	cdcNoResult struct{}
)

type cdcWatchdogTickArgs struct {
	State wdState `json:"state"`
}
type cdcWatchdogTickResult struct {
	State wdState `json:"state"`
}

// cdcStagerWorkflow supervises the eternal stager activity.
func (mod *Service) cdcStagerWorkflow(ctx workflow.Context) error {
	return mod.cdcSuperviseLoop(ctx, CDCStagerWorkflowName, func(c workflow.Context) error {
		_, err := mod.cdcStagerFn(c, cdcNoArgs{}).Get(c)
		return err
	})
}

// cdcApplierWorkflow supervises the eternal applier activity.
func (mod *Service) cdcApplierWorkflow(ctx workflow.Context) error {
	return mod.cdcSuperviseLoop(ctx, CDCApplierWorkflowName, func(c workflow.Context) error {
		_, err := mod.cdcApplierFn(c, cdcNoArgs{}).Get(c)
		return err
	})
}

// cdcSuperviseLoop re-runs a long activity forever (the activity's own retry
// policy handles transient failures; this loop catches terminal exits), with
// continue-as-new to bound workflow history.
func (mod *Service) cdcSuperviseLoop(ctx workflow.Context, name string, run func(workflow.Context) error) error {
	logger := workflow.GetLogger(ctx)
	for i := 0; i < 50; i++ {
		err := run(ctx)
		if ctx.Err() != nil || temporal.IsCanceledError(err) {
			logger.Info("cdc workflow cancelled", "workflow", name)
			return nil
		}
		logger.Warn("cdc activity exited; restarting", "workflow", name, "err", err)
		if serr := workflow.Sleep(ctx, cdcSupervisorBackoff); serr != nil {
			return nil // cancelled during backoff
		}
	}
	return workflow.NewContinueAsNewError(ctx, name)
}
