// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

// Metric Names
const (
	MetricSlurmSyncTotal                          = "maestro_slurm_sync_total"
	MetricSlurmTriggerOnDrainNodeCallbacksTotal   = "maestro_slurm_trigger_on_drain_node_callbacks_total"
	MetricSlurmTriggerOnReserveNodeCallbacksTotal = "maestro_slurm_trigger_on_reserve_node_callbacks_total"

	MetricSlurmOperationErrorsTotal     = "maestro_slurm_operation_errors_total"
	MetricSlurmSyncedNodes              = "maestro_slurm_synced_nodes"
	MetricSlurmMultipleReservationNodes = "maestro_multiple_reservation_nodes"

	// GetAvailableDatacenterNode metrics
	MetricSlurmGetAvailableDatacenterNodeSuccessTotal = "maestro_slurm_get_available_datacenter_node_success_total"
	MetricSlurmGetAvailableDatacenterNodeFailureTotal = "maestro_slurm_get_available_datacenter_node_failure_total"
	MetricSlurmGetAvailableDatacenterNodeAttempts     = "maestro_slurm_get_available_datacenter_node_attempts"

	MetricSlurmSyncTopologyErrorCount = "maestro_slurm_sync_topology_errors_total"
)

// defineMetrics defines the metric collectors used in the Slurm module.
// It is called once in the contructor of the module.
func defineMetrics(metricsModule *metrics.Module) {
	if metricsModule == nil {
		// Some tests do not instantiate the metrics module
		return
	}

	metricsModule.DefineIntCounter(MetricSlurmSyncTotal, "Total number of times the slurm sync has been triggered")
	metricsModule.DefineIntCounter(MetricSlurmTriggerOnDrainNodeCallbacksTotal, "Total number of times the trigger_on_drain_node_callbacks workflows have been triggered")
	metricsModule.DefineIntCounter(MetricSlurmTriggerOnReserveNodeCallbacksTotal, "Total number of times the trigger_on_reserve_node_callbacks workflows have been triggered")

	metricsModule.DefineIntCounter(MetricSlurmOperationErrorsTotal, "Total number of times the slurm operation failed")
	metricsModule.DefineIntGauge(MetricSlurmSyncedNodes, "Number of nodes synced from Slurm into the Remediation Orchestrator database")
	metricsModule.DefineIntGauge(MetricSlurmMultipleReservationNodes, "Number of nodes with an automation reservation and multiple non-allowlisted Slurm reservations")

	metricsModule.DefineIntCounter(MetricSlurmSyncTopologyErrorCount, "Total number of times the slurm sync topology failed")

	// GetAvailableDatacenterNode metrics
	metricsModule.DefineIntCounter(MetricSlurmGetAvailableDatacenterNodeSuccessTotal, "Total number of times GetAvailableDatacenterNode successfully returned a node")
	metricsModule.DefineIntCounter(MetricSlurmGetAvailableDatacenterNodeFailureTotal, "Total number of times GetAvailableDatacenterNode failed to return a node")
	metricsModule.DefineFloatHistogram(MetricSlurmGetAvailableDatacenterNodeAttempts, "Number of attempts per GetAvailableDatacenterNode call", []float64{
		1,  // 1 attempt
		2,  // 2 attempts
		3,  // 3 attempts
		4,  // 4 attempts
		5,  // 5 attempts
		6,  // 6 attempts
		7,  // 7 attempts
		8,  // 8 attempts
		9,  // 9 attempts
		10, // 10 attempts (max)
	})
}

// meterSlurmOperationErrors increments the total number of times the slurm operation failed.
func meterSlurmOperationErrors(ctx workflow.Context, metricsModule *metrics.Module, operation string) {
	metricsModule.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:    MetricSlurmOperationErrorsTotal,
		IncrementValue: 1,
		AttributeValues: map[string]string{
			"operation": operation,
		},
	})
}
