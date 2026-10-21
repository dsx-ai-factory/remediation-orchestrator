// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Match Temporal 1.26.2's default continuation recommendations. The explicit
// guards also apply when a server raises or disables its recommendations.
// Recovery-history measurements cover a full poll plus checkpoint/close; see
// the recovery guide and TestDpuRecoveryHistoryHeadroom for the reserve evidence.
const (
	HistoryEventBudget  = 4096
	HistoryByteBudget   = 4 * 1024 * 1024
	HistoryEventReserve = 64
	// The bounded input, sample, and checkpoint total 832 KiB. The remainder
	// covers event framing and closing commands; the real-server test checks it.
	HistoryByteReserve = 1024 * 1024
)

// HistoryBudgetReached reserves room to checkpoint or escalate before the
// server closes a workflow for exceeding its history limit.
func HistoryBudgetReached(ctx workflow.Context) bool {
	info := workflow.GetInfo(ctx)
	return info.GetContinueAsNewSuggested() ||
		info.GetCurrentHistoryLength() >= HistoryEventBudget-HistoryEventReserve ||
		info.GetCurrentHistorySize() >= HistoryByteBudget-HistoryByteReserve
}

// HistoryBudgetError retains the safety state instead of restarting a script
// whose disruptive-action progress cannot be checkpointed.
func HistoryBudgetError() error {
	return temporal.NewNonRetryableApplicationError(
		"incident workflow history budget reached without a safe checkpoint; retain the durable claim and allocation protection for operator review",
		"incident_history_budget", nil)
}

type (
	incidentSafetyKey struct{}
	incidentSafety    struct{ escalation error }
)

// WithIncidentSafety blocks failure-handler resubmission after an unsafe outcome.
// The workflow-local latch replays from recorded results and is never handed to
// another incident owner through a script restart.
func WithIncidentSafety(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, incidentSafetyKey{}, &incidentSafety{})
}

// EscalateIncident prevents further script calls from bypassing required operator
// recovery. Contexts without incident protection retain their existing behavior.
func EscalateIncident(ctx workflow.Context, cause error) {
	if state, ok := ctx.Value(incidentSafetyKey{}).(*incidentSafety); ok && state.escalation == nil {
		state.escalation = temporal.NewNonRetryableApplicationError(
			"DPU incident requires operator recovery; retain claim and allocation protection", "dpu_incident_escalated", cause)
	}
}

// IncidentEscalation lets the runtime stop before executing failure handlers
// that could repeat an accepted or ambiguous action.
func IncidentEscalation(ctx workflow.Context) error {
	if state, ok := ctx.Value(incidentSafetyKey{}).(*incidentSafety); ok {
		return state.escalation
	}
	return nil
}
