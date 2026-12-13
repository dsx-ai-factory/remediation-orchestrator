// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/workflow"
	"golang.org/x/crypto/ssh"

	sshmod "github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const workloadProbeBudget = 2 * time.Minute

type workloadSettings struct {
	Enabled    bool          `json:"enabled"`
	Interval   time.Duration `json:"interval"`
	ControlTag string        `json:"control_tag,omitempty"`
}

type workloadRefreshArgs struct {
	sshmod.NodeTarget
	TenantUUID uuid.UUID `json:"tenant_uuid"`
	ControlTag string    `json:"control_tag"`
}

func (sm *Module) recordWorkloadSettings(ctx workflow.Context, refresh bool) (workloadSettings, error) {
	var settings workloadSettings
	err := workflow.SideEffect(ctx, func(workflow.Context) any {
		s := workloadSettings{Enabled: sm.workloadSyncEnabled, Interval: sm.syncInterval}
		if refresh {
			s.ControlTag = sm.scontrolNodeTag
		}
		return s
	}).Get(&settings)
	return settings, err
}

// Registry and transport lookups schedule their own activities. A timeout
// on the final activity alone would leave that setup outside the budget.
func withWorkloadBudget[T any](parent workflow.Context, budget time.Duration,
	run func(workflow.Context, time.Time) (*T, error), keepOnExpiry func(*T) bool,
) (*T, error) {
	ctx, cancel := workflow.WithCancel(parent)
	defer cancel()
	deadline := workflow.Now(ctx).Add(budget)
	timer := workflow.NewTimer(ctx, budget)
	workflow.Go(ctx, func(ctx workflow.Context) {
		if timer.Get(ctx, nil) == nil {
			cancel()
		}
	})
	result, err := run(ctx, deadline)
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if ctx.Err() != nil || !workflow.Now(ctx).Before(deadline) {
		// Workflow time advances when the task resumes. A completed activity
		// can already have proved BUSY or acknowledged a successful refresh.
		if err == nil && result != nil && keepOnExpiry(result) {
			return result, nil
		}
		return nil, context.DeadlineExceeded
	}
	return result, err
}

func (sm *Module) refreshAfterDispatch(ctx workflow.Context) {
	if workflow.GetVersion(ctx, "slurm_workload_sync", workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	logger := workflow.GetLogger(ctx)
	settings, err := sm.recordWorkloadSettings(ctx, true)
	if err != nil {
		logger.Warn("failed to read workload sync settings", "err", err)
		return
	}
	if !settings.Enabled {
		return
	}
	id, err := workloadTenant(ctx)
	if err != nil || settings.Interval <= 0 || strings.TrimSpace(settings.ControlTag) == "" {
		logger.Warn("skipping workload refresh without a valid tenant, interval and control tag")
		return
	}
	_, refreshErr := withWorkloadBudget(ctx, min(settings.Interval, workloadProbeBudget), func(ctx workflow.Context, deadline time.Time) (*struct{}, error) {
		// Ordinary sync may fall back to a compute host. The full queue
		// and configuration must come from one verified control host.
		filters := sm.scontrolHostFilters()
		filters.PageSize = 1
		filters.Tags = []string{settings.ControlTag}
		nodes, err := sm.noderegistry.ListNodesWithFilters(ctx, filters)
		if err != nil || nodes == nil || len(nodes.Nodes) != 1 || !currentWorkloadHost(nodes.Nodes[0], id) ||
			!slices.Contains(nodes.Nodes[0].Tags, settings.ControlTag) {
			return nil, errors.New("no verified workload control host")
		}
		target, err := sm.ssh.ResolveNodeTarget(ctx, nodes.Nodes[0])
		if err != nil {
			return nil, errors.New("workload control address unavailable")
		}
		remaining := deadline.Sub(workflow.Now(ctx))
		if remaining <= 0 || ctx.Err() != nil {
			return nil, context.DeadlineExceeded
		}
		return sm.refreshWorkloadFn(ctx, workloadRefreshArgs{NodeTarget: target, TenantUUID: id, ControlTag: settings.ControlTag},
			temporalutil.WithActivityStartToCloseTimeout(remaining), temporalutil.WithActivityScheduleToCloseTimeout(remaining)).Get(ctx)
	}, func(*struct{}) bool { return true })
	if refreshErr != nil && ctx.Err() == nil {
		logger.Warn("Slurm workload refresh failed", "err", refreshErr)
	}
}

func (sm *Module) refreshWorkload(ctx context.Context, args workloadRefreshArgs) (*struct{}, error) {
	if err := sm.checkWorkloadSync(ctx, args.TenantUUID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(args.ControlTag) == "" || args.ControlTag != sm.scontrolNodeTag {
		return nil, errors.New("workload control tag changed")
	}
	var refreshErr error
	err := sm.ssh.ExecuteWithTarget(ctx, args.NodeTarget, func(client *ssh.Client) error {
		refreshErr = sm.collectWorkload(ctx, args.TenantUUID, streamWorkloadCommand(client))
		return refreshErr
	})
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if refreshErr != nil {
		return nil, refreshErr
	}
	if err != nil {
		return nil, workloadConnectionError(err)
	}
	return &struct{}{}, nil
}
