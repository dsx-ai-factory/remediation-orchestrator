// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func (m *Module) registerTickCheck(w worker.Worker) {
	// the next scheduled run is the retry, and a long one would hold it back
	check := temporalutil.RegisterActivity(w, "touchless", "check_ticks", m.checkTicks,
		temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: time.Minute},
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{MaximumAttempts: 1}))
	w.RegisterWorkflow(touchless.TickCheckWorkflowName, func(ctx workflow.Context) error {
		_, err := check(ctx, struct{}{}).Get(ctx)
		return err
	})
}

func (m *Module) checkTicks(ctx context.Context, _ struct{}) (*struct{}, error) {
	records, err := pipeline.ListPipelineStates(ctx, m.pool)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, stored := range records {
		if err := m.checkPipelineTicks(ctx, stored); err != nil {
			errs = append(errs, fmt.Errorf("check ticks of pipeline %s: %w", stored.Name, err))
		}
	}
	return &struct{}{}, errors.Join(errs...)
}

func (m *Module) checkPipelineTicks(ctx context.Context, stored pipeline.PipelineStateRecord) error {
	facts, err := readTickFacts(ctx, activity.GetClient(ctx), stored.Scope)
	if err != nil {
		return err
	}
	state, reason := touchless.JudgeTicks(facts)
	if state == "" {
		return pipeline.ClearPipelineState(ctx, m.pool, stored.Scope)
	}
	turnedFailed := state == pipeline.PipelineStateFailed && stored.State != pipeline.PipelineStateFailed
	recovered := state == pipeline.PipelineStateOK && stored.State == pipeline.PipelineStateFailed
	if m.slackDirectSender != nil && (turnedFailed || recovered) {
		if err := m.postPipelineState(ctx, stored, state, reason); err != nil {
			// storing the new state would lose the notice, so the next run must still see the old one
			return err
		}
	}
	return pipeline.RecordPipelineState(ctx, m.pool, stored.Scope, state, reason)
}

func (m *Module) postPipelineState(ctx context.Context, stored pipeline.PipelineStateRecord, state pipeline.PipelineState, reason string) error {
	encoded, err := pipeline.ReadRegisteredSpec(ctx, m.pool, stored.Scope)
	if err != nil {
		return err
	}
	channel, err := touchless.RegisteredNotificationChannel(encoded, stored.Name)
	if err != nil {
		return err
	}
	return m.postPipelineNotification(ctx, sendPipelineNotificationArgs{
		Channel:        channel,
		Status:         string(state),
		ScriptName:     stored.Scope.ScriptName,
		EntrypointName: stored.Scope.EntrypointName,
		Condition:      "scheduled ticks",
		Reason:         reason,
	}, stored.Name)
}
