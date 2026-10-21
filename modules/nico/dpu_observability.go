// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dpurecovery"
)

const dpuAuditEvent = "DPU remediation audit"

type dpuRecoveryOutcome string

const (
	dpuRecoveryRejected  dpuRecoveryOutcome = "rejected"
	dpuRecoveryRecovered dpuRecoveryOutcome = "recovered"
	dpuRecoveryEscalated dpuRecoveryOutcome = "escalated"
	dpuRecoveryTimeout   dpuRecoveryOutcome = "timeout"
	dpuRecoveryCancelled dpuRecoveryOutcome = "cancelled"
)

func auditDpuAction(ctx context.Context, dataHall, incidentKey, operation, outcome, stage string, target DpuTargetRequest, err error) {
	info := activity.GetInfo(ctx)
	fields := []any{
		"operation", operation, "outcome", outcome, "stage", stage, "data_hall", dataHall,
		"host_machine_id", target.HostMachineID, "dpu_machine_id", target.DpuMachineID,
		"site_id", target.SiteID, "incident_key", incidentKey,
		"workflow_id", info.WorkflowExecution.ID, "run_id", info.WorkflowExecution.RunID,
		"activity_id", info.ActivityID, "activity_attempt", info.Attempt,
		"acknowledge_attached_instance", target.AcknowledgeAttachedInstance,
		"expected_instance_id", target.ExpectedInstanceID, "expected_tenant_id", target.ExpectedTenantID,
	}
	if err != nil {
		fields = append(fields, "error", err.Error())
		activity.GetLogger(ctx).Warn(dpuAuditEvent, fields...)
		return
	}
	activity.GetLogger(ctx).Info(dpuAuditEvent, fields...)
}

func dpuReprovisionModeLabel(mode string) string {
	if mode == dpuReprovisionSet || mode == dpuReprovisionClear {
		return mode
	}
	return "invalid"
}

func dpuPreflightOutcome(err error) string {
	var applicationError *temporal.ApplicationError
	if errors.As(err, &applicationError) && applicationError.Type() == "dpu_target_ineligible" {
		return "rejected"
	}
	return "preflight_failure"
}

func dpuReprovisionFailureOutcome(err error) string {
	var response *httpResponseError
	if errors.As(err, new(*notSubmittedError)) || errors.As(err, new(*definitiveResponseError)) ||
		errors.As(err, new(*notFoundError)) || errors.As(err, new(*unauthorizedError)) ||
		errors.As(err, new(*forbiddenError)) || errors.As(err, new(*conflictError)) ||
		(errors.As(err, &response) && response.statusCode >= http.StatusBadRequest && response.statusCode < http.StatusInternalServerError) {
		return "rejected"
	}
	return "ambiguous_failure"
}

func (a *activities) recordDpuReprovision(ctx context.Context, mode, outcome, stage string) {
	if a.metrics.dpuReprovisionRequests != nil {
		a.metrics.dpuReprovisionRequests.Add(ctx, 1, metric.WithAttributes(
			attribute.String("mode", dpuReprovisionModeLabel(mode)), attribute.String("outcome", outcome), attribute.String("stage", stage),
		))
	}
}

func recordDpuRecovery(ctx workflow.Context, args DpuRecoveryArgs, started time.Time, outcome dpuRecoveryOutcome, result *dpurecovery.Result, err error) {
	action := args.Action
	if action != "restart" && action != "firmware" {
		action = "invalid"
	}
	reason := "invalid_request"
	switch {
	case outcome == dpuRecoveryCancelled:
		reason = "cancelled"
	case err != nil:
		reason = err.Error()
	case result != nil:
		reason = result.Reason
	}
	// Temporal's workflow handler suppresses replay. Identities and arbitrary
	// recovery reasons stay in audit records rather than metric dimensions.
	metrics := workflow.GetMetricsHandler(ctx).WithTags(map[string]string{"action": action, "outcome": string(outcome)})
	metrics.Counter("maestro_nico_dpu_recovery_results_total").Inc(1)
	metrics.Timer("maestro_nico_dpu_recovery_duration_seconds").Record(workflow.Now(ctx).Sub(started))
	info := workflow.GetInfo(ctx)
	fields := []any{
		"operation", "recovery", "action", action, "outcome", outcome, "reason", reason,
		"data_hall", args.DataHall, "site_id", args.SiteID,
		"host_machine_id", args.HostMachineID, "dpu_machine_ids", args.DpuMachineIDs,
		"incident_key", args.IncidentKey, "workflow_id", info.WorkflowExecution.ID, "run_id", info.WorkflowExecution.RunID,
	}
	if outcome != dpuRecoveryRecovered {
		workflow.GetLogger(ctx).Warn(dpuAuditEvent, fields...)
		return
	}
	workflow.GetLogger(ctx).Info(dpuAuditEvent, fields...)
}
