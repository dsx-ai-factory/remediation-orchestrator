// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package claim

import (
	"context"
	"errors"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dpurecovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type (
	completeDpuRecoveryArgs   struct{ Evidence *dpurecovery.Result }
	completeDpuRecoveryResult struct{ Completed bool }
)

func (m *Module) completeDpuRecoveryActivity(ctx context.Context, args completeDpuRecoveryArgs) (*completeDpuRecoveryResult, error) {
	if !m.config.EnableDurableClaims {
		return nil, temporal.NewNonRetryableApplicationError("durable claims are disabled", "claim_disabled", nil)
	}
	info := activity.GetInfo(ctx)
	owner := claimOwner{WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID}
	if err := args.Evidence.ValidateOwnerIdentity(owner.WorkflowID, owner.RunID); err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), "claim_invalid_recovery", err)
	}
	evidence := args.Evidence
	err := (&claimStore{pool: m.pool}).complete(ctx, durableClaimArgs{
		Pool: "nico-host/" + evidence.HostMachineID, Identity: evidence.DataHall + "/" + evidence.SiteID,
		IncidentKey: evidence.IncidentKey,
	}, owner, evidence.VerifiedAt, evidence.ValidUntil)
	if err != nil {
		if errors.Is(err, errClaimInvalid) || errors.Is(err, errClaimIdentityMismatch) || errors.Is(err, errClaimOwnerMismatch) {
			return nil, temporal.NewNonRetryableApplicationError(err.Error(), "claim_invalid_recovery", err)
		}
		return nil, err
	}
	return &completeDpuRecoveryResult{Completed: true}, nil
}

func (m *Module) addDpuCompletionBinding(dict scriptrt.StarDict) {
	dict["complete_dpu_recovery"] = scriptrt.MakeStarFn(
		"Complete this workflow run's durable nico-host/<host-id> claim using fresh typed evidence from nico.wait_for_dpu_recovery. Requires the same verified data-hall/site identity and incident; foreign, failed, expired, or dictionary evidence is rejected. The recorded cooldown starts on completion. NICo allocation exclusion is not removed. Example: claim.complete_dpu_recovery(recovery_result).",
		[]scriptrt.Param{{Name: "recovery", Doc: "Recovered typed result returned in this workflow by NICo's recovery monitor."}},
		[]scriptrt.Return{{Name: "completed", Doc: "Whether verified owner completion succeeded."}},
		func(ctx workflow.Context, evidence *dpurecovery.Result) (bool, error) {
			info := workflow.GetInfo(ctx)
			if err := evidence.ValidateOwner(info.WorkflowExecution.ID, info.WorkflowExecution.RunID, workflow.Now(ctx)); err != nil {
				return false, err
			}
			result, err := m.completeDpuRecoveryFn(ctx, completeDpuRecoveryArgs{Evidence: evidence}).Get(ctx)
			if err != nil {
				return false, err
			}
			return result.Completed, nil
		},
	)
}
