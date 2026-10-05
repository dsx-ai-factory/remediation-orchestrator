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
	"fmt"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

const (
	workflowConsistencyCheckInterval = 5 * time.Minute

	ambientFFConsistencyCheckWorkflowName = "featureflags/ambient_ff_consistency_check"
	ambientFFConsistencyCheckScheduleID   = "featureflags/ambient_ff_consistency_check_schedule"
)

// Failure types for maestro_ambient_ff_query_failures_total
const (
	FailureTypeQueryAllAmbientFlagsFailed = "query_all_ambient_flags_failed"
	FailureTypeNoAmbientFlagsHandlers     = "no_ambient_flags_handlers"
	FailureTypeDecodeAmbientFlagsFailed   = "decode_ambient_flags_failed"
	FailureTypeGetAllFeatureFlagsFailed   = "get_all_feature_flags_failed"
	FailureTypeQueryTimeout               = "query_timeout"
	FailureTypeUnknownError               = "unknown_error"
)

// mismatchKind classifies how a flag diverges between the store and a workflow's
// ambient map. Emitted as the mismatch_kind attribute on the per-flag gauge.
type mismatchKind string

const (
	mismatchAmbientOnlyEnabled  mismatchKind = "ambient_only_enabled"  // ambient has flag=true, store missing
	mismatchAmbientOnlyDisabled mismatchKind = "ambient_only_disabled" // ambient has flag=false, store missing
	mismatchStoreOnlyEnabled    mismatchKind = "store_only_enabled"    // store has flag=true, ambient missing
	mismatchStoreOnlyDisabled   mismatchKind = "store_only_disabled"   // store has flag=false, ambient missing
	mismatchValueDiffer         mismatchKind = "value_differ"          // present on both sides with different values
)

// allMismatchKinds is the fixed set of kinds, used for zero-fill emission so
// stale series are cleared when a mismatch resolves.
var allMismatchKinds = []mismatchKind{
	mismatchAmbientOnlyEnabled,
	mismatchAmbientOnlyDisabled,
	mismatchStoreOnlyEnabled,
	mismatchStoreOnlyDisabled,
	mismatchValueDiffer,
}

type consistencyChecker struct {
	runAmbientFFConsistencyCheckFn temporalutil.ExecuteActivityFunc[runAmbientFFConsistencyCheckArgs, runAmbientFFConsistencyCheckResult]
}

type (
	runAmbientFFConsistencyCheckArgs struct{}
	// runAmbientFFConsistencyCheckResult is the output of the ambient FF consistency checker activity.
	// Used for workflow logging and tests; metrics are emitted inside the activity.
	runAmbientFFConsistencyCheckResult struct {
		WorkflowsChecked                 int
		QueryFailures                    int
		MismatchCount                    int
		MismatchWorkflowsByTenantAndFlag map[string]map[string]map[mismatchKind]int64
	}
)

func (fm *Module) initConsistencyChecker(w worker.Worker) error {
	if fm.metrics == nil {
		return fmt.Errorf("metrics module is required")
	}

	fm.runAmbientFFConsistencyCheckFn = temporalutil.RegisterActivity(w, "featureflags", "ambient_ff_consistency_check", fm.runAmbientFFConsistencyCheck, temporalutil.Timeout{
		StartToClose:    5 * time.Minute,
		ScheduleToClose: 5 * time.Minute,
	})

	if err := fm.defineConsistencyCheckerMetrics(); err != nil {
		return fmt.Errorf("failed to define consistency checker metrics: %w", err)
	}

	w.RegisterWorkflow(ambientFFConsistencyCheckWorkflowName, fm.AmbientFFConsistencyCheckWorkflow)
	return nil
}

// ScheduleSpecs implements core.ScheduleProvider to trigger the ambient FF consistency
// checker workflow on a fixed interval. The moduleloader calls this automatically.
func (fm *Module) ScheduleSpecs(taskQueue string) []client.ScheduleOptions {
	return []client.ScheduleOptions{{
		ID: ambientFFConsistencyCheckScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{
				{Every: workflowConsistencyCheckInterval},
			},
		},
		Action: &client.ScheduleWorkflowAction{
			ID:        ambientFFConsistencyCheckScheduleID,
			Workflow:  ambientFFConsistencyCheckWorkflowName,
			TaskQueue: taskQueue,
		},
	}}
}

// AmbientFFConsistencyCheckWorkflow is a thin wrapper that invokes the checker activity.
func (fm *Module) AmbientFFConsistencyCheckWorkflow(ctx workflow.Context) (*runAmbientFFConsistencyCheckResult, error) {
	logger := workflow.GetLogger(ctx)

	result, err := fm.runAmbientFFConsistencyCheckFn(ctx, runAmbientFFConsistencyCheckArgs{}).Get(ctx)
	if err != nil {
		logger.Error("ambient FF consistency check failed", "error", err)
		return nil, err
	}

	logger.Info("ambient FF consistency check completed",
		"workflows_checked", result.WorkflowsChecked,
		"query_failures", result.QueryFailures,
		"mismatches", result.MismatchCount,
	)
	return result, nil
}

// runAmbientFFConsistencyCheck compares store feature flags to ambient flag values in running script
// workflows and emits bounded-cardinality metrics.
func (fm *Module) runAmbientFFConsistencyCheck(ctx context.Context, args runAmbientFFConsistencyCheckArgs) (*runAmbientFFConsistencyCheckResult, error) {
	_ = args
	tc := temporalutil.ClientFromContext(ctx)
	if tc == nil {
		return nil, fmt.Errorf("%w: no temporal client in context", ErrTemporalClientNotFound)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	ctx = tenantcontext.WithTenantUUIDInContext(ctx, tenantUUID.String())

	var (
		workflowsChecked    int
		queryFailures       int
		totalMismatches     int
		mismatchGaugeValues = make(map[string]map[mismatchKind]int64)
		gaugeFlags          = make(map[string]struct{})
	)

	runningWorkflows, err := fm.store.GetRunningWorkflowRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGetRunningWorkflowsFailed, err)
	}

	storeFlags, err := fm.store.GetAllFeatureFlags(ctx)
	if err != nil {
		wrappedErr := fmt.Errorf("%w: %v", ErrGetAllFeatureFlagsFailed, err)
		fm.logger.Error("failed to get feature flags", "tenant_uuid", tenantUUID, "error", err)
		fm.recordQueryFailure(ctx, wrappedErr)
		return nil, wrappedErr
	}
	for flagName := range storeFlags {
		gaugeFlags[flagName] = struct{}{}
	}

	for _, run := range runningWorkflows {
		workflowsChecked++

		ambientFlags, qerr := fm.queryAllAmbientFlags(ctx, tc, run.WorkflowID, run.RunID)
		if qerr != nil {
			queryFailures++
			fm.logger.Error("failed to query all ambient flags", "tenant_uuid", tenantUUID, "error", qerr)
			fm.recordQueryFailure(ctx, qerr)
			continue
		}

		if ambientFlags == nil {
			continue
		}

		for flagName, kind := range fm.getAmbientFlagMismatches(storeFlags, ambientFlags) {
			totalMismatches++
			byGaugeKind, ok := mismatchGaugeValues[flagName]
			if !ok {
				byGaugeKind = make(map[mismatchKind]int64, len(allMismatchKinds))
				mismatchGaugeValues[flagName] = byGaugeKind
			}
			byGaugeKind[kind]++
		}
	}

	mismatchWorkflowsByTenantAndFlag := make(map[string]map[string]map[mismatchKind]int64)
	if len(mismatchGaugeValues) > 0 {
		mismatchWorkflowsByTenantAndFlag[tenantUUID.String()] = mismatchGaugeValues
	}

	if _, err := fm.metrics.SetIntGauge(ctx, metrics.SetIntGaugeArgs{
		GaugeName:  metricAmbientFFCheckedWorkflowsTotal,
		GaugeValue: int64(workflowsChecked),
		AttributeValues: map[string]string{
			"tenant_uuid": tenantUUID.String(),
		},
	}); err != nil {
		fm.logger.Error("failed to record checked workflows gauge", "tenant_uuid", tenantUUID, "error", err)
	}

	// Per-(tenant, flag, kind) mismatch gauge. Zero-fill every known tenant flag
	// across every kind so a kind that resolved doesn't leave a stale nonzero series.
	// LIMITATION: ambient-only mismatches for deleted flags can only be zero-filled
	// while the flag is still visible in a current mismatch.
	// Once both store and workflow ambient state stop reporting the flag,
	// this checker no longer has a current-run source for that tenant/flag key.
	for flagName := range mismatchGaugeValues {
		gaugeFlags[flagName] = struct{}{}
	}
	for flagName := range gaugeFlags {
		for _, kind := range allMismatchKinds {
			if _, err := fm.metrics.SetIntGauge(ctx, metrics.SetIntGaugeArgs{
				GaugeName:  metricAmbientFFMismatchWorkflowsByFlag,
				GaugeValue: mismatchGaugeValues[flagName][kind],
				AttributeValues: map[string]string{
					"tenant_uuid":   tenantUUID.String(),
					"flag_name":     flagName,
					"mismatch_kind": string(kind),
				},
			}); err != nil {
				fm.logger.Error("failed to record mismatch workflows by flag gauge",
					"tenant_uuid", tenantUUID, "flag_name", flagName, "mismatch_kind", string(kind), "error", err)
			}
		}
	}

	return &runAmbientFFConsistencyCheckResult{
		WorkflowsChecked:                 workflowsChecked,
		QueryFailures:                    queryFailures,
		MismatchCount:                    totalMismatches,
		MismatchWorkflowsByTenantAndFlag: mismatchWorkflowsByTenantAndFlag,
	}, nil
}

// getAmbientFlagMismatches classifies every divergent flag between the store and a
// workflow's ambient map into one of five mismatchKinds. Flags present on both
// sides with matching values are omitted.
func (fm *Module) getAmbientFlagMismatches(storeFlags, ambientFlags map[string]bool) map[string]mismatchKind {
	out := make(map[string]mismatchKind)
	for flagName, storeVal := range storeFlags {
		ambientVal, ok := ambientFlags[flagName]
		switch {
		case !ok && storeVal:
			out[flagName] = mismatchStoreOnlyEnabled
		case !ok:
			out[flagName] = mismatchStoreOnlyDisabled
		case storeVal != ambientVal:
			out[flagName] = mismatchValueDiffer
		}
	}
	for flagName, ambientVal := range ambientFlags {
		if _, ok := storeFlags[flagName]; ok {
			continue
		}
		if ambientVal {
			out[flagName] = mismatchAmbientOnlyEnabled
		} else {
			out[flagName] = mismatchAmbientOnlyDisabled
		}
	}
	return out
}

// Compile-time check that *Module implements core.ScheduleProvider.
var _ core.ScheduleProvider = (*Module)(nil)
