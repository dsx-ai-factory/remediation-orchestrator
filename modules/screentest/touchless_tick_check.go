// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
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
	statuses, err := pipeline.ListTickStatuses(ctx, m.pool)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, stored := range statuses {
		if err := m.checkPipelineTicks(ctx, stored); err != nil {
			errs = append(errs, fmt.Errorf("check ticks of pipeline %s: %w", stored.Name, err))
		}
	}
	return &struct{}{}, errors.Join(errs...)
}

func (m *Module) checkPipelineTicks(ctx context.Context, stored pipeline.TickStatus) error {
	tc := activity.GetClient(ctx)
	facts, err := readTickFacts(ctx, tc, stored.Scope)
	if err != nil {
		return err
	}
	facts.StoredState = stored.State
	verdict := touchless.JudgeTicks(facts)
	if verdict.State == "" {
		return pipeline.ClearTickState(ctx, m.pool, stored.Scope)
	}
	state, reason := verdict.State, verdict.Reason
	ended, err := endTicks(ctx, tc, verdict.End)
	for _, tick := range ended {
		reason += fmt.Sprintf("; ended tick %s, stuck on a %s", tick.WorkflowID, tick.Condition)
	}
	if err != nil {
		state = pipeline.TickStateFailed
		reason += "; " + err.Error()
	}
	// a failed pipeline does need someone to act, so it must not also be told otherwise
	if m.slackDirectSender != nil && state != pipeline.TickStateFailed {
		for _, tick := range ended {
			if err := m.postEndedTick(ctx, stored, tick, facts.NextTickAt()); err != nil {
				m.logger.ErrorContext(ctx, "failed to post ended pipeline tick", "pipeline", stored.Name, "workflow_id", tick.WorkflowID, "error", err)
			}
		}
	}
	turnedFailed := state == pipeline.TickStateFailed && stored.State != pipeline.TickStateFailed
	recovered := state == pipeline.TickStateOK && stored.State == pipeline.TickStateFailed
	if m.slackDirectSender != nil && (turnedFailed || recovered) {
		if err := m.postTickNotice(ctx, stored, string(state), reason, ""); err != nil {
			// storing the new state would lose the notice, so the next run must still see the old one
			m.logger.ErrorContext(ctx, "failed to post pipeline tick state", "pipeline", stored.Name, "state", state, "error", err)
			return nil
		}
	}
	return pipeline.RecordTickState(ctx, m.pool, stored.Scope, state, reason)
}

func endTicks(ctx context.Context, tc client.Client, ticks []touchless.TickToEnd) ([]touchless.TickToEnd, error) {
	var ended []touchless.TickToEnd
	var errs []error
	for _, tick := range ticks {
		err := tc.TerminateWorkflow(ctx, tick.WorkflowID, tick.RunID, tick.TerminationReason)
		var notFound *serviceerror.NotFound
		if errors.As(err, &notFound) {
			// the tick closed on its own since it was read
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("could not end tick %s, stuck on a %s: %w", tick.WorkflowID, tick.Condition, err))
			continue
		}
		ended = append(ended, tick)
	}
	return ended, errors.Join(errs...)
}

func (m *Module) postEndedTick(ctx context.Context, stored pipeline.TickStatus, tick touchless.TickToEnd, nextTickAt time.Time) error {
	reason := fmt.Sprintf("tick %s was stuck on a %s", tick.WorkflowID, tick.Condition)
	if !nextTickAt.IsZero() {
		reason += "; next tick due " + nextTickAt.UTC().Format(time.RFC3339)
	}
	return m.postTickNotice(ctx, stored, "TICK ENDED", reason, "No action required")
}

func (m *Module) postTickNotice(ctx context.Context, stored pipeline.TickStatus, status, reason, action string) error {
	encoded, err := pipeline.ReadRegisteredSpec(ctx, m.pool, stored.Scope)
	if err != nil {
		return err
	}
	var spec struct {
		Bindings struct {
			NotificationChannel string `json:"notification_channel"`
		} `json:"bindings"`
	}
	if err := json.Unmarshal(encoded, &spec); err != nil {
		return fmt.Errorf("decode notification channel: %w", err)
	}
	channel := strings.TrimSpace(spec.Bindings.NotificationChannel)
	if channel == "" {
		return errors.New("registered spec declares no notification channel")
	}
	return m.postPipelineNotification(ctx, sendPipelineNotificationArgs{
		Channel:        channel,
		Status:         status,
		ScriptName:     stored.Scope.ScriptName,
		EntrypointName: stored.Scope.EntrypointName,
		Condition:      "scheduled ticks",
		Reason:         reason,
		Action:         action,
	}, stored.Name)
}
