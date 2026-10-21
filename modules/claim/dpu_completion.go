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

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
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
		func(ctx workflow.Context, evidence *dpurecovery.Result) (completed bool, returnErr error) {
			outcome := "rejected"
			defer func() {
				workflow.GetMetricsHandler(ctx).WithTags(map[string]string{"outcome": outcome}).Counter("maestro_dpu_claim_completions_total").Inc(1)
				info := workflow.GetInfo(ctx)
				fields := []any{"operation", "claim_completion", "outcome", outcome, "workflow_id", info.WorkflowExecution.ID, "run_id", info.WorkflowExecution.RunID}
				if evidence != nil {
					fields = append(fields, "host_machine_id", evidence.HostMachineID, "incident_key", evidence.IncidentKey, "data_hall", evidence.DataHall, "site_id", evidence.SiteID)
				}
				if returnErr != nil {
					fields = append(fields, "error", returnErr.Error())
					workflow.GetLogger(ctx).Warn("DPU remediation audit", fields...)
					return
				}
				workflow.GetLogger(ctx).Info("DPU remediation audit", fields...)
			}()
			info := workflow.GetInfo(ctx)
			if err := evidence.ValidateOwner(info.WorkflowExecution.ID, info.WorkflowExecution.RunID, workflow.Now(ctx)); err != nil {
				return false, err
			}
			outcome = "failed"
			result, err := m.completeDpuRecoveryFn(ctx, completeDpuRecoveryArgs{Evidence: evidence}).Get(ctx)
			if err != nil {
				return false, err
			}
			if result.Completed {
				outcome = "completed"
			}
			return result.Completed, nil
		},
	)
}
