// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

const (
	collectHeartbeatTimeout = 30 * time.Second
	// Record more often than the heartbeat timeout; the SDK may batch sends.
	collectHeartbeatInterval = 5 * time.Second
)

type collectorState struct {
	BrokerURL string
	ClientID  string
	Topics    []string
}

// The cleanup command remains executable for older workflows that can run
// cleanup at both script load and function completion. It no longer owns I/O.
type (
	deregisterWorkflowArgs struct {
		WorkflowID string `json:"workflow_id"`
		RunID      string `json:"run_id"`
	}
	deregisterWorkflowResult struct{}
	ensureConnectedArgs      struct{}
	ensureConnectedResult    struct{}
)

func legacyEnsureConnected(context.Context, ensureConnectedArgs) (*ensureConnectedResult, error) {
	return nil, temporal.NewNonRetryableApplicationError("legacy MQTT activity cannot run after collector ownership", "LegacyMQTTActivity", nil)
}

func noopDeregisterWorkflow(context.Context, deregisterWorkflowArgs) (*deregisterWorkflowResult, error) {
	return &deregisterWorkflowResult{}, nil
}

func (m *Module) registerActivities(w worker.Worker) {
	legacyTimeout := temporalutil.Timeout{StartToClose: 10 * time.Second}
	m.deregisterWorkflowFn = temporalutil.RegisterActivity(w, "mqtt", "deregister-workflow", noopDeregisterWorkflow, legacyTimeout)
	m.ensureConnectedFn = temporalutil.RegisterActivity(w, "mqtt", "ensure-connected", legacyEnsureConnected, legacyTimeout)

	m.collectFn = temporalutil.RegisterActivity(w, "mqtt", "collect", m.collectActivity,
		temporalutil.Timeout{
			StartToClose:     365 * 24 * time.Hour,
			HeartbeatTimeout: collectHeartbeatTimeout,
		}, temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
			InitialInterval:    time.Second,
			BackoffCoefficient: 2,
			MaximumInterval:    10 * time.Second,
		}))
}

func (m *Module) collectActivity(ctx context.Context, previous collectorState) (*collectorState, error) {
	current, err := m.runtime.collect(ctx, previous)
	outcome := "config_changed"
	if err != nil {
		outcome = "error"
	}
	m.consumerHealthChecks.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	if err != nil {
		return nil, err
	}
	return &current, nil
}
