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
	"testing"

	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/identity"
)

func TestPrepareSchedulePreservesGlobalIDs(t *testing.T) {
	t.Parallel()

	_, options, err := prepareGlobalSchedule(context.Background(), GlobalScheduleRequest{
		ID:       "module-sync",
		ActionID: "module-sync-run",
		Options: client.ScheduleOptions{Action: &client.ScheduleWorkflowAction{
			Workflow: "sync",
		}},
	})
	if err != nil {
		t.Fatalf("prepareGlobalSchedule() error = %v", err)
	}
	if options.ID != "module-sync" {
		t.Fatalf("schedule ID = %q, want module-sync", options.ID)
	}
	action := options.Action.(*client.ScheduleWorkflowAction)
	if action.ID != "module-sync-run" {
		t.Fatalf("action ID = %q, want module-sync-run", action.ID)
	}
}

func TestPrepareGlobalSchedule_PreparedScheduleContextIdentityIsWorkflowActorMaestroSchedulerWhenActorIdentityIsMissing(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	missingActorContext := context.Background()
	want = identity.ForWorkflow("maestro-scheduler")
	preparedScheduleContext, _, prepareScheduleError := prepareGlobalSchedule(missingActorContext, createGlobalScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareGlobalSchedule_PreparedScheduleContextIdentityRemainsWhenActorIdentityIsHuman(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	humanActorContext := identity.WithIdentity(context.Background(), identity.ForUser("eat-more@tacos.com", ""))
	want = identity.FromContext(humanActorContext)
	preparedScheduleContext, _, prepareScheduleError := prepareGlobalSchedule(humanActorContext, createGlobalScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareGlobalSchedule_PreparedScheduleContextIdentityRemainsWhenActorIdentityIsWorkflow(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	workflowActorContext := identity.WithIdentity(context.Background(), identity.ForWorkflow("scheduled-repair"))
	want = identity.FromContext(workflowActorContext)
	preparedScheduleContext, _, prepareScheduleError := prepareGlobalSchedule(workflowActorContext, createGlobalScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareGlobalSchedule_PreparedScheduleContextIdentityIsWorkflowActorMaestroSchedulerWhenActorIdentityIsInvalid(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	invalidActorContext := identity.WithIdentity(context.Background(), identity.Identity{Type: identity.Type("invalid-type"), ActorID: "non-empty-actor-id"})
	want = identity.ForWorkflow("maestro-scheduler")
	preparedScheduleContext, _, prepareScheduleError := prepareGlobalSchedule(invalidActorContext, createGlobalScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func createGlobalScheduleRequestForIdentityTests() GlobalScheduleRequest {
	return GlobalScheduleRequest{
		ID:       "temporal-workflow-indexer",
		ActionID: "temporal-workflow-indexer-run",
		Options: client.ScheduleOptions{
			Action: &client.ScheduleWorkflowAction{
				Workflow: "temporal-workflow-indexer",
			},
		},
	}
}
