// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import (
	"context"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

func TestBuildScheduleUpdateIncludesTypedSearchAttributes(t *testing.T) {
	createdByKey := temporal.NewSearchAttributeKeyKeyword("CreatedBy")
	options := client.ScheduleOptions{
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: time.Hour}},
		},
		Action: &client.ScheduleWorkflowAction{Workflow: "test-workflow"},
		TypedSearchAttributes: temporal.NewSearchAttributes(
			createdByKey.ValueSet("test.schedule"),
		),
	}

	update := buildScheduleUpdate(client.ScheduleUpdateInput{
		Description: client.ScheduleDescription{
			Schedule: client.Schedule{
				Spec:   &client.ScheduleSpec{},
				Action: &client.ScheduleWorkflowAction{Workflow: "old-workflow"},
			},
		},
	}, options)

	if update.TypedSearchAttributes == nil {
		t.Fatal("expected typed search attributes on schedule update")
	}
	createdBy, ok := update.TypedSearchAttributes.GetKeyword(createdByKey)
	if !ok || createdBy != "test.schedule" {
		t.Fatalf("got CreatedBy search attribute %q (present: %v), want test.schedule", createdBy, ok)
	}
}

func TestBuildScheduleUpdateReconcilesExplicitPolicy(t *testing.T) {
	update := buildScheduleUpdate(client.ScheduleUpdateInput{
		Description: client.ScheduleDescription{Schedule: client.Schedule{
			Spec: &client.ScheduleSpec{},
			Policy: &client.SchedulePolicies{
				Overlap:       enums.SCHEDULE_OVERLAP_POLICY_ALLOW_ALL,
				CatchupWindow: time.Hour,
			},
		}},
	}, client.ScheduleOptions{
		Spec:          client.ScheduleSpec{},
		Action:        &client.ScheduleWorkflowAction{Workflow: "poll"},
		Overlap:       enums.SCHEDULE_OVERLAP_POLICY_SKIP,
		CatchupWindow: 30 * time.Second,
	})

	if update.Schedule.Policy == nil {
		t.Fatal("updated schedule policy is nil")
	}
	if got := update.Schedule.Policy.Overlap; got != enums.SCHEDULE_OVERLAP_POLICY_SKIP {
		t.Fatalf("overlap = %v, want SKIP", got)
	}
	if got := update.Schedule.Policy.CatchupWindow; got != 30*time.Second {
		t.Fatalf("catchup window = %v, want 30s", got)
	}
}

func TestBuildScheduleUpdatePreservesPolicyWhenUnspecified(t *testing.T) {
	want := &client.SchedulePolicies{
		Overlap:       enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE,
		CatchupWindow: time.Hour,
	}
	update := buildScheduleUpdate(client.ScheduleUpdateInput{
		Description: client.ScheduleDescription{Schedule: client.Schedule{
			Spec:   &client.ScheduleSpec{},
			Policy: want,
		}},
	}, client.ScheduleOptions{
		Spec:   client.ScheduleSpec{},
		Action: &client.ScheduleWorkflowAction{Workflow: "existing"},
	})

	if update.Schedule.Policy != want {
		t.Fatalf("unspecified policy = %+v, want existing policy %+v", update.Schedule.Policy, want)
	}
}

func TestCreateMaestroSchedulerIdentity_IsWorkflowActorMaestroScheduler(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	want = identity.ForWorkflow("maestro-scheduler")
	got = createMaestroSchedulerIdentity()
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCreateContextWithMaestroSchedulerIdentity_OnlyAddsSchedulerIdentity(t *testing.T) {
	t.Parallel()

	type preexistingKey struct{}
	var original context.Context
	var want context.Context
	var got context.Context
	original = context.WithValue(context.Background(), preexistingKey{}, "preexisting-value")
	want = identity.WithIdentity(original, identity.ForWorkflow("maestro-scheduler"))
	got = createContextWithMaestroSchedulerIdentity(original)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
