// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mqtt

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type registerArgs struct {
	Topic      string `json:"topic"`
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
	SignalName string `json:"signal_name"`
}

type registerResult struct{}

type deregisterWorkflowArgs struct {
	WorkflowID string `json:"workflow_id"`
	RunID      string `json:"run_id"`
}

type deregisterWorkflowResult struct{}

type ensureConnectedArgs struct{}

type ensureConnectedResult struct{}

var mqttActivityTimeout = temporalutil.Timeout{
	StartToClose: 10 * time.Second,
}

func (m *Module) registerActivities(w worker.Worker) {
	m.registerFn = temporalutil.RegisterActivity(
		w, "mqtt", "register",
		m.registerActivity,
		mqttActivityTimeout,
	)
	m.deregisterWorkflowFn = temporalutil.RegisterActivity(
		w, "mqtt", "deregister-workflow",
		m.deregisterWorkflowActivity,
		mqttActivityTimeout,
	)
	m.ensureConnectedFn = temporalutil.RegisterActivity(
		w, "mqtt", "ensure-connected",
		m.ensureConnectedActivity,
		mqttActivityTimeout,
	)
}

func (m *Module) registerActivity(ctx context.Context, args registerArgs) (*registerResult, error) {
	if err := m.ensureConnected(ctx); err != nil {
		return nil, err
	}
	if err := m.registry.register(args.Topic, args.WorkflowID, args.RunID, args.SignalName); err != nil {
		return nil, err
	}
	return &registerResult{}, nil
}

func (m *Module) deregisterWorkflowActivity(_ context.Context, args deregisterWorkflowArgs) (*deregisterWorkflowResult, error) {
	registry := m.initializedRegistry()
	if registry == nil {
		return &deregisterWorkflowResult{}, nil
	}
	registry.deregisterWorkflow(args.WorkflowID, args.RunID)
	return &deregisterWorkflowResult{}, nil
}

func (m *Module) ensureConnectedActivity(ctx context.Context, _ ensureConnectedArgs) (*ensureConnectedResult, error) {
	err := m.ensureConnected(ctx)
	m.recordConsumerHealth(ctx, err)
	if err != nil {
		return nil, err
	}
	return &ensureConnectedResult{}, nil
}

func (m *Module) initializedRegistry() *topicRegistry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.registry
}

func (m *Module) recordConsumerHealth(ctx context.Context, checkErr error) {
	if m.consumerHealthChecks == nil {
		return
	}
	outcome := "disconnected"
	if checkErr != nil {
		outcome = "error"
	} else if registry := m.initializedRegistry(); registry != nil {
		registry.mu.RLock()
		mqttClient := registry.client
		registry.mu.RUnlock()
		if mqttClient != nil && mqttClient.IsConnectionOpen() {
			outcome = "connected"
		}
	}
	// Silence on an incident topic is normal. Check the actual transport and
	// entrypoint refresh instead of inferring consumer health from event volume.
	m.consumerHealthChecks.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}
