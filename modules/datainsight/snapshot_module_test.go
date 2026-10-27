// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package datainsight

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
)

type snapshotRecordingWorker struct {
	workflows  []string
	activities []string
}

func (w *snapshotRecordingWorker) RegisterWorkflow(name string, _ any) {
	w.workflows = append(w.workflows, name)
}

func (w *snapshotRecordingWorker) RegisterActivity(name string, _ any) {
	w.activities = append(w.activities, name)
}

func (*snapshotRecordingWorker) RegisterDynamicActivity(any) {}
func (*snapshotRecordingWorker) RegisterDynamicWorkflow(any) {}
func (*snapshotRecordingWorker) Run(<-chan any) error        { return nil }
func (*snapshotRecordingWorker) Start() (func(), error)      { return func() {}, nil }
func (*snapshotRecordingWorker) Stop()                       {}
func (*snapshotRecordingWorker) TaskQueue() string           { return "snapshot-test-queue" }

func TestLakehouseSnapshotRegistrationAndScheduleContract(t *testing.T) {
	complete := ModuleConfig{
		ZerobusEndpoint:        "https://zerobus.example.test",
		DatabricksWorkspace:    "https://workspace.example.test",
		DatabricksWorkspaceID:  "123456789",
		DatabricksCatalog:      "example_catalog",
		DatabricksSchema:       "example_schema",
		DatabricksClientID:     "example-client",
		DatabricksClientSecret: "example-secret",
		DatabricksHTTPPath:     "/sql/1.0/warehouses/example-warehouse",
		DatabricksPAT:          "example-pat",
	}

	missingEndpoint := complete
	missingEndpoint.ZerobusEndpoint = ""
	missingPAT := complete
	missingPAT.DatabricksPAT = ""
	missingHTTPPath := complete
	missingHTTPPath.DatabricksHTTPPath = ""

	for _, test := range []struct {
		name string
		cfg  ModuleConfig
		want bool
	}{
		{name: "disabled without integrations", cfg: ModuleConfig{}, want: false},
		{name: "disabled without Zerobus endpoint", cfg: missingEndpoint, want: false},
		{name: "disabled without Databricks PAT", cfg: missingPAT, want: false},
		{name: "disabled without Databricks HTTP path", cfg: missingHTTPPath, want: false},
		{name: "enabled with complete integration", cfg: complete, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			w := &snapshotRecordingWorker{}
			mod, err := NewModule(&test.cfg, w, nil, slogt.New(t))
			if err != nil {
				t.Fatalf("NewModule() error = %v", err)
			}

			if test.want {
				if len(w.workflows) != 1 || w.workflows[0] != "datainsight/lakehouse_sync" {
					t.Fatalf("registered workflows = %v, want [datainsight/lakehouse_sync]", w.workflows)
				}
				if len(w.activities) != 1 || w.activities[0] != "datainsight/lakehouse_sync" {
					t.Fatalf("registered activities = %v, want [datainsight/lakehouse_sync]", w.activities)
				}
			} else if len(w.workflows) != 0 || len(w.activities) != 0 {
				t.Fatalf("disabled registration = workflows %v activities %v, want none", w.workflows, w.activities)
			}

			specs := mod.ScheduleSpecs("snapshot-task-queue")
			if !test.want {
				if len(specs) != 0 {
					t.Fatalf("disabled ScheduleSpecs() = %v, want none", specs)
				}
				return
			}
			if len(specs) != 1 {
				t.Fatalf("ScheduleSpecs() returned %d specs, want 1", len(specs))
			}
			spec := specs[0]
			if spec.ID != "schedule_lakehouse_sync" {
				t.Errorf("schedule ID = %q, want schedule_lakehouse_sync", spec.ID)
			}
			if len(spec.Spec.CronExpressions) != 1 || spec.Spec.CronExpressions[0] != "0 1 * * *" {
				t.Errorf("cron expressions = %v, want [0 1 * * *]", spec.Spec.CronExpressions)
			}
			if spec.Spec.TimeZoneName != "America/Los_Angeles" {
				t.Errorf("time zone = %q, want America/Los_Angeles", spec.Spec.TimeZoneName)
			}
			action, ok := spec.Action.(*client.ScheduleWorkflowAction)
			if !ok {
				t.Fatalf("schedule action = %T, want *client.ScheduleWorkflowAction", spec.Action)
			}
			if action.ID != "schedule_lakehouse_sync" {
				t.Errorf("schedule action ID = %q, want schedule_lakehouse_sync", action.ID)
			}
			if action.Workflow != "datainsight/lakehouse_sync" || action.TaskQueue != "snapshot-task-queue" {
				t.Errorf("schedule action = %#v", action)
			}
			if len(action.Args) != 0 {
				t.Errorf("schedule action args = %v, want empty payload", action.Args)
			}
		})
	}
}

func TestLakehouseSnapshotWorkflowDispatchContract(t *testing.T) {
	w := &snapshotRecordingWorker{}
	mod, err := NewModule(&ModuleConfig{
		ZerobusEndpoint:        "https://zerobus.example.test",
		DatabricksWorkspace:    "https://workspace.example.test",
		DatabricksWorkspaceID:  "123456789",
		DatabricksCatalog:      "example_catalog",
		DatabricksSchema:       "example_schema",
		DatabricksClientID:     "example-client",
		DatabricksClientSecret: "example-secret",
		DatabricksHTTPPath:     "/sql/1.0/warehouses/example-warehouse",
		DatabricksPAT:          "example-pat",
	}, w, nil, slogt.New(t))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}

	var attempts []activity.Info
	var attemptTimes []time.Time
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(mod.lakehouseSyncWorkflow)
	env.RegisterActivityWithOptions(
		func(context.Context, lakehouseSyncArgs) (*lakehouseSyncResult, error) {
			return nil, errors.New("retryable snapshot failure")
		},
		activity.RegisterOptions{Name: "datainsight/lakehouse_sync"},
	)
	env.SetOnActivityStartedListener(func(got *activity.Info, _ context.Context, input converter.EncodedValues) {
		var args lakehouseSyncArgs
		if err := input.Get(&args); err != nil {
			t.Errorf("decode empty activity input: %v", err)
		}
		copy := *got
		attempts = append(attempts, copy)
		attemptTimes = append(attemptTimes, env.Now())
	})
	env.ExecuteWorkflow(mod.lakehouseSyncWorkflow)
	if err := env.GetWorkflowError(); err == nil {
		t.Fatal("lakehouseSyncWorkflow() error = nil, want final activity failure")
	}
	if len(attempts) != 5 {
		t.Fatalf("snapshot activity attempts = %d, want 5", len(attempts))
	}
	info := &attempts[0]
	if info.ActivityType.Name != "datainsight/lakehouse_sync" {
		t.Errorf("activity name = %q, want datainsight/lakehouse_sync", info.ActivityType.Name)
	}
	if info.StartToCloseTimeout != 3*time.Hour || info.ScheduleToCloseTimeout != 12*time.Hour {
		t.Errorf("activity timeouts = start %v schedule %v, want 3h and 12h", info.StartToCloseTimeout, info.ScheduleToCloseTimeout)
	}
	if info.HeartbeatTimeout != 0 {
		t.Errorf("heartbeat timeout = %v, want none", info.HeartbeatTimeout)
	}
	for i, attempt := range attempts {
		if attempt.Attempt != int32(i+1) {
			t.Errorf("attempt[%d].Attempt = %d, want %d", i, attempt.Attempt, i+1)
		}
		if i > 0 {
			wantBackoff := time.Minute * time.Duration(1<<(i-1))
			if got := attemptTimes[i].Sub(attemptTimes[i-1]); got != wantBackoff {
				t.Errorf("attempt[%d] backoff = %v, want %v", i, got, wantBackoff)
			}
		}
	}
}
