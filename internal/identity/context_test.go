// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package identity

import (
	"context"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestWithIdentityRoundTrip(t *testing.T) {
	want := ForUser("user@nvidia.com", "repl_abc").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})
	ctx := WithIdentity(context.Background(), want)
	if got := FromContext(ctx); got != want {
		t.Errorf("FromContext() = %+v, want %+v", got, want)
	}
}

func TestFromContextZeroValueOnEmpty(t *testing.T) {
	got := FromContext(context.Background())
	if got.Valid() {
		t.Errorf("FromContext(bg) = %+v, want zero Identity", got)
	}
}

func TestFromContextWrongTypeReturnsZero(t *testing.T) {
	ctx := context.WithValue(context.Background(), contextKey{}, "not an Identity")
	if got := FromContext(ctx); got.Valid() {
		t.Errorf("FromContext with wrong-typed value = %+v, want zero", got)
	}
}

func TestWithIdentityInWorkflowRoundTrip(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	want := ForUser("user@nvidia.com", "repl_abc").WithTenant(TenantIdentity{
		TenantUUID: "00000000-0000-0000-0000-000000000001",
		TenantID:   "default",
	})

	testWorkflow := func(ctx workflow.Context) (Identity, error) {
		ctx = WithIdentityInWorkflow(ctx, want)
		return FromWorkflowContext(ctx), nil
	}

	env.ExecuteWorkflow(testWorkflow)
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow failed: %v", err)
	}

	var got Identity
	if err := env.GetWorkflowResult(&got); err != nil {
		t.Fatalf("GetWorkflowResult: %v", err)
	}
	if got != want {
		t.Errorf("FromWorkflowContext = %+v, want %+v", got, want)
	}
}
