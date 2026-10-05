// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

type (
	testActivityArgs   struct{}
	testActivityResult struct{}
)

func testActivity(ctx context.Context, args testActivityArgs) (*testActivityResult, error) {
	return &testActivityResult{}, nil
}

func getTestWorkflowFunc(activityFn temporalutil.ExecuteActivityFunc[testActivityArgs, testActivityResult]) func(ctx workflow.Context) error {
	return func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			ScheduleToCloseTimeout: 10 * time.Second,
		})
		_, err := activityFn(ctx, testActivityArgs{}).Get(ctx)
		return err
	}
}

func TestTemporalSchedules(t *testing.T) {
	ctx := context.Background()

	tc := temporaltest.SetupInProcessTestTemporal(t).GetClient()

	taskQueue := "test-queue"
	w := worker.NewTemporalWorker(tc, taskQueue)
	if _, err := w.Start(); err != nil {
		t.Fatalf("failed to start worker: %v", err)
	}
	t.Cleanup(func() {
		w.Stop()
	})

	workflowName := "test-workflow"
	activityFn := temporalutil.RegisterActivity(w, "test", "test-activity", testActivity, temporalutil.DefaultFastTimeout)
	w.RegisterWorkflow(workflowName, getTestWorkflowFunc(activityFn))

	scheduleID := "test-schedule"
	scheduleSpec := client.ScheduleSpec{
		Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}},
	}
	scheduleAction := client.ScheduleWorkflowAction{
		Workflow:  workflowName,
		TaskQueue: taskQueue,
	}
	opts := client.ScheduleOptions{
		Spec:   scheduleSpec,
		Action: &scheduleAction,
	}
	createOrUpdate := func() error {
		return workflowexec.Global().CreateOrUpdateSchedule(ctx, tc, workflowexec.GlobalScheduleRequest{
			ID: scheduleID, ActionID: scheduleID, Options: opts,
		})
	}

	// create
	if err := createOrUpdate(); err != nil {
		t.Fatalf("failed to create schedule: %v", err)
	}

	// update
	opts.Spec.Intervals[0].Every = 2 * time.Hour
	opts.TypedSearchAttributes = temporal.NewSearchAttributes(
		temporal.NewSearchAttributeKeyKeyword("CreatedBy").ValueSet("test.schedule"),
	)
	if err := createOrUpdate(); err != nil {
		t.Fatalf("failed to update schedule: %v", err)
	}
	if _, describeErr := tc.ScheduleClient().GetHandle(ctx, scheduleID).Describe(ctx); describeErr != nil {
		t.Fatalf("failed to describe updated schedule: %v", describeErr)
	}
	// delete
	if err := temporalutil.DeleteSchedule(ctx, tc, scheduleID); err != nil {
		t.Fatalf("failed to delete schedule: %v", err)
	}

	// get after delete
	if _, err := temporalutil.GetSchedule(ctx, tc, scheduleID); !temporalutil.IsScheduleNotFound(err) {
		t.Fatalf("expected schedule to be deleted, got %v", err)
	}

	// create again
	if err := createOrUpdate(); err != nil {
		t.Fatalf("failed to create schedule: %v", err)
	}

	// get
	h, getErr := temporalutil.GetSchedule(ctx, tc, scheduleID)
	if getErr != nil {
		t.Fatalf("failed to get schedule: %v", getErr)
	}

	// describe
	description, describeErr := h.Describe(ctx)
	if describeErr != nil {
		t.Fatalf("failed to describe schedule: %v", describeErr)
	}
	sch := description.Schedule
	if sch.Spec.Intervals[0].Every != scheduleSpec.Intervals[0].Every {
		t.Fatalf("got %v interval, want %v", sch.Spec.Intervals[0].Every, scheduleSpec.Intervals[0].Every)
	}
	if sch.Spec.Jitter != time.Minute {
		t.Fatalf("got %v jitter, want %v", sch.Spec.Jitter, time.Minute)
	}

	// verify error before any trigger (schedule has never been run)
	_, completedErr := temporalutil.GetScheduleLastCompletedTime(ctx, tc, scheduleID)

	if completedErr == nil {
		t.Fatal("expected error before any trigger, got nil")
	}
	if !strings.Contains(completedErr.Error(), "no completed workflow runs") {
		t.Fatalf("expected 'no completed workflow runs' error, got: %v", completedErr)
	}

	// trigger
	wfRun := temporaltest.TriggerScheduledWorkflowRun(t, ctx, tc, scheduleID)
	if runErr := wfRun.Get(ctx, nil); runErr != nil {
		t.Fatalf("failed to get workflow run: %v", runErr)
	}

	// verify completed time is recent after trigger
	lastCompleted, completedErr := temporalutil.GetScheduleLastCompletedTime(ctx, tc, scheduleID)
	if completedErr != nil {
		t.Fatalf("failed to get last completed time after trigger: %v", completedErr)
	}
	if lastCompleted.IsZero() {
		t.Fatal("expected non-zero time after trigger")
	}
	if time.Since(lastCompleted) > time.Minute {
		t.Fatalf("expected recent completed time, got %v ago", time.Since(lastCompleted))
	}

	// get after pause
	if pauseErr := temporalutil.PauseSchedule(ctx, tc, scheduleID); pauseErr != nil {
		t.Fatalf("failed to pause schedule: %v", pauseErr)
	}
	h, getErr = temporalutil.GetSchedule(ctx, tc, scheduleID)
	if getErr != nil {
		t.Fatalf("failed to get schedule: %v", getErr)
	}
	description, describeErr = h.Describe(ctx)
	if describeErr != nil {
		t.Fatalf("failed to describe schedule: %v", describeErr)
	}
	if !description.Schedule.State.Paused {
		t.Fatalf("expected schedule to be paused")
	}

	// try pausing a paused schedule
	if pauseErr := temporalutil.PauseSchedule(ctx, tc, scheduleID); pauseErr != nil {
		t.Fatalf("failed to pause schedule: %v", pauseErr)
	}

	// get after unpause
	if unpauseErr := temporalutil.UnpauseSchedule(ctx, tc, scheduleID); unpauseErr != nil {
		t.Fatalf("failed to unpause schedule: %v", unpauseErr)
	}
	h, getErr = temporalutil.GetSchedule(ctx, tc, scheduleID)
	if getErr != nil {
		t.Fatalf("failed to get schedule: %v", getErr)
	}
	description, describeErr = h.Describe(ctx)
	if describeErr != nil {
		t.Fatalf("failed to describe schedule: %v", describeErr)
	}
	if description.Schedule.State.Paused {
		t.Fatalf("expected schedule to be unpaused")
	}
}

func TestIsScheduleNotFound(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "nil",
		},
		{
			name: "service error",
			err:  serviceerror.NewNotFound("missing schedule"),
			want: true,
		},
		{
			name: "wrapped service error",
			err:  fmt.Errorf("describe schedule: %w", serviceerror.NewNotFound("missing schedule")),
			want: true,
		},
		{
			name: "not found text",
			err:  fmt.Errorf("schedule test-schedule not found"),
		},
		{
			name: "wrapped does not exist text",
			err:  fmt.Errorf("schedule test-schedule does not exist: not found"),
		},
		{
			name: "namespace not found",
			err:  serviceerror.NewNamespaceNotFound("test-namespace"),
		},
		{
			name: "unrelated not found text",
			err:  fmt.Errorf("script not found in analysis log"),
		},
		{
			name: "other error",
			err:  fmt.Errorf("permission denied"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := temporalutil.IsScheduleNotFound(tt.err); got != tt.want {
				t.Fatalf("IsScheduleNotFound(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
