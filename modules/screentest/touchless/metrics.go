// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The metrics wrapper: pipeline counters through the metrics module
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
)

// metricsModule is the slice of the metrics module the wrapper performs
// against
type metricsModule interface {
	IncrementIntCounterFromWorkflow(ctx workflow.Context, args metrics.IncrementIntCounterArgs) (*metrics.IncrementIntCounterResult, error)
}

// counterMetrics implements MetricsCapability over the metrics module
type counterMetrics struct {
	metrics metricsModule
}

var _ MetricsCapability = (*counterMetrics)(nil)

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
