// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"errors"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestIncidentHistoryGuardStopsBeforeExternalCall(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetCurrentHistorySize(temporalutil.HistoryByteBudget)
	called := false
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		thread := &starlark.Thread{Name: "incident"}
		scriptrt.WithTemporalThreadModifier(ctx)(thread)
		if err := incidentHistoryGuard("nico.dpu_power", thread, nil, nil, ""); err != nil {
			return err
		}
		called = true
		return nil
	})
	if called || env.GetWorkflowError() == nil || !strings.Contains(env.GetWorkflowError().Error(), "retain the durable claim") {
		t.Fatalf("external call=%v error=%v", called, env.GetWorkflowError())
	}
}

func TestIncidentEscalationPreventsFailureHandlerResubmission(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	resubmitted := false
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = temporalutil.WithIncidentSafety(ctx)
		temporalutil.EscalateIncident(ctx, errors.New("accepted action response lost"))
		thread := &starlark.Thread{Name: "incident-failure-handler"}
		scriptrt.WithTemporalThreadModifier(ctx)(thread)
		if err := incidentHistoryGuard("nico.dpu_reprovision_set", thread, nil, nil, ""); err != nil {
			return err
		}
		resubmitted = true
		return nil
	})
	if resubmitted || env.GetWorkflowError() == nil || !strings.Contains(env.GetWorkflowError().Error(), "retain claim") {
		t.Fatalf("resubmitted=%v error=%v", resubmitted, env.GetWorkflowError())
	}
}
