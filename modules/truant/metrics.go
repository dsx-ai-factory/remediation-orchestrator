// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

const (
	// MetricFactCheckNodesDrainedTotal tracks the total number of nodes drained by fact check actions
	MetricFactCheckNodesDrainedTotal = "maestro_fact_check_nodes_drained_total"

	// MetricFactCheckDomainsDrainedTotal tracks the total number of domains drained by fact check actions
	MetricFactCheckDomainsDrainedTotal = "maestro_fact_check_domains_drained_total"

	// MetricFactCheckNodesReservedTotal tracks the total number of nodes reserved by fact check actions
	MetricFactCheckNodesReservedTotal = "maestro_fact_check_nodes_reserved_total"

	// MetricFactCheckAllNodesActionedTotal tracks the total number of nodes actioned (drained or reserved) by fact check actions
	MetricFactCheckAllNodesActionedTotal = "maestro_fact_check_all_nodes_actioned_total"

	// MetricFactCheckErrorsTotal tracks the total number of errors encountered during fact check actions
	MetricFactCheckErrorsTotal = "maestro_fact_check_errors_total"

	// MetricFactCheckWorkflowRunsTotal increments when the fact-check workflow completes without
	// action errors. It is the freshness signal for the "no successful workflow runs" alert —
	// a timeout, failed run, or partial run with action errors never bumps this counter.
	MetricFactCheckWorkflowRunsTotal = "maestro_fact_check_workflow_runs_total"
)

func defineMetrics(mod *Module) {
	if mod.metrics == nil {
		return
	}

	mod.metrics.DefineIntCounter(
		MetricFactCheckNodesDrainedTotal,
		"Total number of nodes drained by fact check actions",
	)

	mod.metrics.DefineIntCounter(
		MetricFactCheckDomainsDrainedTotal,
		"Total number of domains drained by fact check actions",
	)

	mod.metrics.DefineIntCounter(
		MetricFactCheckNodesReservedTotal,
		"Total number of nodes reserved by fact check actions",
	)

	mod.metrics.DefineIntCounter(
		MetricFactCheckAllNodesActionedTotal,
		"Total number of nodes actioned (drained or reserved) by fact check actions",
	)

	mod.metrics.DefineIntCounter(
		MetricFactCheckErrorsTotal,
		"Total number of errors encountered during fact check actions",
	)

	mod.metrics.DefineIntCounter(
		MetricFactCheckWorkflowRunsTotal,
		"Total number of successful fact-check workflow runs; freshness signal for stall detection",
	)
}

func (m *Module) recordFactCheckMetrics(ctx workflow.Context, result *FactCheckActionHandlerResult) {
	if m.metrics == nil || result == nil {
		return
	}

	clusterID := m.config.FactCheckActionHandlerConfig.ClusterID
	attrs := map[string]string{
		"cluster_id":      clusterID,
		"datacenter_name": m.datacenter,
	}

	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckNodesDrainedTotal,
		IncrementValue:  int64(len(result.NodesDrained)),
		AttributeValues: attrs,
	})

	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckDomainsDrainedTotal,
		IncrementValue:  int64(len(result.DomainsDrained)),
		AttributeValues: attrs,
	})

	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckNodesReservedTotal,
		IncrementValue:  int64(len(result.NodesReserved)),
		AttributeValues: attrs,
	})

	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckAllNodesActionedTotal,
		IncrementValue:  int64(len(result.AllNodesActioned)),
		AttributeValues: attrs,
	})

	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckErrorsTotal,
		IncrementValue:  int64(len(result.Errors)),
		AttributeValues: attrs,
	})

	if !factCheckRunSucceeded(result) {
		return
	}

	// Only clean completions advance the freshness signal. Partial runs still complete in
	// Temporal and record their action/error metrics, but repeated partial runs keep the
	// existing no-success alert active.
	m.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     MetricFactCheckWorkflowRunsTotal,
		IncrementValue:  1,
		AttributeValues: attrs,
	})
}

func factCheckRunSucceeded(result *FactCheckActionHandlerResult) bool {
	return len(result.Errors) == 0
}
