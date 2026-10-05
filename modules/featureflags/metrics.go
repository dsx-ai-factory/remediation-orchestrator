// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package featureflags

import (
	"context"
	"errors"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

const (
	metricAmbientFFCheckedWorkflowsTotal   = "maestro_ambient_ff_checked_workflows"
	metricAmbientFFQueryFailuresTotal      = "maestro_ambient_ff_query_failures_total"
	metricAmbientFFMismatchWorkflowsByFlag = "maestro_ambient_ff_mismatch_workflows_by_flag"
)

// defineConsistencyCheckerMetrics registers the gauges and counter used by the ambient
// feature flag consistency checker. The metrics module adds a datacenter_name attribute
// to every sample and emits a companion "<name>_last_updated_timestamp" gauge so
// dashboards can pick the freshest sample when multiple workers report for the same
// attribute set.
func (fm *Module) defineConsistencyCheckerMetrics() error {
	if err := fm.metrics.DefineIntGauge(metricAmbientFFCheckedWorkflowsTotal, "Number of workflows checked for a tenant in the last ambient FF consistency run"); err != nil {
		return fmt.Errorf("failed to define checked workflows gauge: %w", err)
	}
	if err := fm.metrics.DefineIntGauge(metricAmbientFFMismatchWorkflowsByFlag, "Number of workflows with a mismatch, by tenant_uuid, flag_name, and mismatch_kind (ambient_only_enabled, ambient_only_disabled, store_only_enabled, store_only_disabled, value_differ)"); err != nil {
		return fmt.Errorf("failed to define mismatch workflows by flag gauge: %w", err)
	}
	if err := fm.metrics.DefineIntCounter(metricAmbientFFQueryFailuresTotal, "Query, visibility, or store read failures during ambient FF consistency check"); err != nil {
		return fmt.Errorf("failed to define query failures counter: %w", err)
	}
	return nil
}

// ambientFFConsistencyFailureType maps a consistency checker error to a
// bounded-cardinality failure_type label.
func ambientFFConsistencyFailureType(err error) string {
	switch {
	case errors.Is(err, ErrQueryAllAmbientFlagsFailed):
		return FailureTypeQueryAllAmbientFlagsFailed
	case errors.Is(err, ErrDecodeAmbientFlagsFailed):
		return FailureTypeDecodeAmbientFlagsFailed
	case errors.Is(err, ErrGetAllFeatureFlagsFailed):
		return FailureTypeGetAllFeatureFlagsFailed
	case errors.Is(err, ErrNoAmbientHandlers):
		return FailureTypeNoAmbientFlagsHandlers
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return FailureTypeQueryTimeout
	default:
		return FailureTypeUnknownError
	}
}

// recordQueryFailure maps a consistency checker error to a bounded-cardinality
// failure_type label and increments the counter.
func (fm *Module) recordQueryFailure(ctx context.Context, err error) {
	failureType := ambientFFConsistencyFailureType(err)

	if _, incErr := fm.metrics.IncrementIntCounter(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     metricAmbientFFQueryFailuresTotal,
		IncrementValue:  1,
		AttributeValues: map[string]string{"failure_type": failureType},
	}); incErr != nil {
		fm.logger.ErrorContext(ctx, "failed to record ambient FF query failure metric", "error", incErr)
	}
}
