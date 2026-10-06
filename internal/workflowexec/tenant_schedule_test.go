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
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

func TestPrepareSchedule_PreparedScheduleContextIdentityIsWorkflowActorMaestroSchedulerWhenActorIdentityIsMissing(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	missingActorContext := createContextWithIdentityTestTenant()
	preparedScheduleContext, _, prepareScheduleError := NewTenantExecutor(ModeMulti).prepareSchedule(missingActorContext, createTenantScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	want = identity.ForWorkflow("maestro-scheduler").WithTenant(createIdentityTestTenant())
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareSchedule_PreparedScheduleContextIdentityRemainsWhenActorIdentityIsHuman(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	humanActorContext := identity.WithIdentity(context.Background(), identity.ForUser("eat-more@tacos.com", "").WithTenant(createIdentityTestTenant()))
	want = identity.FromContext(humanActorContext)
	preparedScheduleContext, _, prepareScheduleError := NewTenantExecutor(ModeMulti).prepareSchedule(humanActorContext, createTenantScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareSchedule_PreparedScheduleContextIdentityRemainsWhenActorIdentityIsWorkflow(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	workflowActorContext := identity.WithIdentity(context.Background(), identity.ForWorkflow("scheduled-repair").WithTenant(createIdentityTestTenant()))
	want = identity.FromContext(workflowActorContext)
	preparedScheduleContext, _, prepareScheduleError := NewTenantExecutor(ModeMulti).prepareSchedule(workflowActorContext, createTenantScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPrepareSchedule_PreparedScheduleContextIdentityIsWorkflowActorMaestroSchedulerWhenActorIdentityIsInvalid(t *testing.T) {
	t.Parallel()

	var want identity.Identity
	var got identity.Identity
	invalidActorContext := identity.WithIdentity(createContextWithIdentityTestTenant(), identity.Identity{Type: identity.Type("invalid-type"), ActorID: "non-empty-actor-id"})
	want = identity.ForWorkflow("maestro-scheduler").WithTenant(createIdentityTestTenant())
	preparedScheduleContext, _, prepareScheduleError := NewTenantExecutor(ModeMulti).prepareSchedule(invalidActorContext, createTenantScheduleRequestForIdentityTests())
	failTestIfError(t, prepareScheduleError)
	got = identity.FromContext(preparedScheduleContext)
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func createIdentityTestTenant() identity.TenantIdentity {
	return identity.TenantIdentity{
		TenantUUID: "11111111-1111-4111-8111-111111111111",
		TenantID:   "bacon-tenant",
	}
}

func createContextWithIdentityTestTenant() context.Context {
	var tenantIdentity identity.TenantIdentity
	var createdContext context.Context
	tenantIdentity = createIdentityTestTenant()
	createdContext = tenantcontext.WithTenantUUIDInContext(context.Background(), tenantIdentity.TenantUUID)
	createdContext = tenantcontext.WithTenantIDInContext(createdContext, tenantIdentity.TenantID)
	return createdContext
}

func createTenantScheduleRequestForIdentityTests() TenantScheduleRequest {
	return TenantScheduleRequest{
		ID:       LogicalID("e2e_touchless_screen_test_pipeline"),
		ActionID: LogicalID("e2e_touchless_screen_test_pipeline"),
		Options: client.ScheduleOptions{
			Action: &client.ScheduleWorkflowAction{
				Workflow: "script-workflow",
			},
		},
	}
}
