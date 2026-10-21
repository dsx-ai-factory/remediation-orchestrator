// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package telemetry

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Counter tracks runtime usage of the cluster_id parameter across Remediation Orchestrator
// Go functions. Used to drive the cluster_id sunset by surfacing which
// functions still receive non-empty cluster_id values per environment.
//
// Metric name: maestro_cluster_id_usage_total
// Attributes:
//   - function: short identifier for the call site (e.g. "screentest.mark_node_state")
//   - state:    "set" if clusterID != "", otherwise "empty"
const clusterIDUsageMetricName = "maestro_cluster_id_usage_total"

var (
	clusterIDUsageCounter     metric.Int64Counter
	clusterIDUsageCounterOnce sync.Once
	clusterIDUsageInitErr     error
)

func clusterIDUsage() (metric.Int64Counter, error) {
	clusterIDUsageCounterOnce.Do(func() {
		meter := otel.GetMeterProvider().Meter("maestro-cluster-id-usage")
		clusterIDUsageCounter, clusterIDUsageInitErr = meter.Int64Counter(
			clusterIDUsageMetricName,
			metric.WithDescription("Calls into Go functions that accept a cluster_id parameter, partitioned by whether the value is empty or set. Drives cluster_id sunset planning."),
		)
	})
	return clusterIDUsageCounter, clusterIDUsageInitErr
}

// RecordClusterIDUsageWorkflow increments the cluster_id usage counter for the
// named function. Callable from Temporal workflow code as well as regular Go
// code: the workflowcheck:ignore directive on this function suppresses the
// non-determinism check for the context.Background() call, which is intentional
// (OTel needs a stdlib context, Temporal's workflow.Context is incompatible).
// The metric is fire-and-forget observability used to drive cluster_id sunset
// planning, and slight over-counting during workflow replays is acceptable.
// Failures to bind the counter are silent.
//
//workflowcheck:ignore non-deterministic metric emission is intentional
func RecordClusterIDUsageWorkflow(function, clusterID string) {
	counter, err := clusterIDUsage()
	if err != nil || counter == nil {
		return
	}
	state := "set"
	if clusterID == "" {
		state = "empty"
	}
	counter.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("function", function),
		attribute.String("state", state),
	))
}
