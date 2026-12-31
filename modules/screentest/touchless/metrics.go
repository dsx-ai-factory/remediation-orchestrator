// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The metrics wrapper: pipeline counters through the metrics module
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

// the metrics module drops increments of a counter missing here, with only a
// log line to show for it
var counters = []struct{ name, description string }{
	{"touchless_launches_performed", "Number of screen test launches started, by phase"},
	{"touchless_records_written", "Number of record actions performed, by phase"},
	{"touchless_launches_refused", "Number of screen test launches refused, by phase"},
	{"touchless_launches_unknown", "Number of screen test launches whose start could not be confirmed, by phase"},
	{"touchless_node_transitions", "Number of nodes moved out of a phase, by phase, result and destination"},
	{"touchless_phase_ticks", "Number of phase ticks, by phase and outcome"},
	{"touchless_reconcile_actions", "Number of nodes a reconcile placement action covered, by phase, action and outcome"},
	{"touchless_reconcile_ticks", "Number of reconcile passes, by phase and outcome"},
	{"touchless_notification_sends_failed", "Number of notification sends that failed, by phase"},
}

// metricsModule is the slice of the metrics module the wrapper performs
// against
type metricsModule interface {
	DefineIntCounter(name, description string) error
	IncrementIntCounterFromWorkflow(ctx workflow.Context, args metrics.IncrementIntCounterArgs) (*metrics.IncrementIntCounterResult, error)
}

// counterMetrics implements MetricsCapability over the metrics module
type counterMetrics struct {
	metrics metricsModule
}

var _ MetricsCapability = (*counterMetrics)(nil)

func defineCounters(module metricsModule) error {
	for _, counter := range counters {
		if err := module.DefineIntCounter(counter.name, counter.description); err != nil {
			return fmt.Errorf("define counter %s: %w", counter.name, err)
		}
	}
	return nil
}

func newCounterMetrics(module metricsModule) *counterMetrics {
	return &counterMetrics{metrics: module}
}

func (c *counterMetrics) Increment(ctx workflow.Context, name string, labels map[string]string) error {
	if _, err := c.metrics.IncrementIntCounterFromWorkflow(ctx, metrics.IncrementIntCounterArgs{
		CounterName:     name,
		IncrementValue:  1,
		AttributeValues: labels,
	}); err != nil {
		return fmt.Errorf("increment %s: %w", name, err)
	}
	return nil
}
