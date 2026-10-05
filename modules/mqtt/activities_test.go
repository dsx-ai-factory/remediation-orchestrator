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
	"fmt"
	"log/slog"
	"slices"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

func newModuleWithRegistry(t *testing.T, r *topicRegistry) *Module {
	t.Helper()
	return &Module{
		cfg:      &ModuleConfig{},
		logger:   slogt.New(t),
		registry: r,
	}
}

func TestRegisterActivity(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)
	m := newModuleWithRegistry(t, r)

	_, err := m.registerActivity(context.Background(), registerArgs{
		Topic:      "/test/topic",
		WorkflowID: "wf-1",
		RunID:      "run-1",
		SignalName: "sig-1",
	})
	if err != nil {
		t.Fatalf("registerActivity failed: %v", err)
	}

	if r.subscriberCount("/test/topic") != 1 {
		t.Error("expected subscription to be added")
	}
}

func TestRegisterActivityEnsureConnected(t *testing.T) {
	mockMQTT := newMockMQTTClient()
	m := &Module{
		cfg:    &ModuleConfig{BrokerURL: "tcp://test:1883"},
		sc:     &mockSignalstoreClient{},
		logger: slogt.New(t),
		connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
			return mockMQTT, nil
		},
	}

	ctx := temporalutil.WithClient(context.Background(), &mockTemporalClient{})
	_, err := m.registerActivity(ctx, registerArgs{
		Topic:      "/test/lazy",
		WorkflowID: "wf-1",
		RunID:      "run-1",
		SignalName: "sig-1",
	})
	if err != nil {
		t.Fatalf("registerActivity failed: %v", err)
	}

	if m.registry == nil {
		t.Fatal("expected registry to be initialized via ensureConnected")
	}
	if m.registry.subscriberCount("/test/lazy") != 1 {
		t.Error("expected subscription to be added after lazy connect")
	}
}

func TestRegisterActivityConnectError(t *testing.T) {
	m := &Module{
		cfg:    &ModuleConfig{BrokerURL: "tcp://unreachable:1883"},
		sc:     &mockSignalstoreClient{},
		logger: slogt.New(t),
		connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
			return nil, fmt.Errorf("connection refused")
		},
	}

	ctx := temporalutil.WithClient(context.Background(), &mockTemporalClient{})
	_, err := m.registerActivity(ctx, registerArgs{
		Topic:      "/test/fail",
		WorkflowID: "wf-1",
		RunID:      "run-1",
		SignalName: "sig-1",
	})
	if err == nil {
		t.Fatal("expected error from registerActivity when connection fails")
	}
	if m.registry != nil {
		t.Error("registry should remain nil after failed connection")
	}
}

func TestDeregisterWorkflowActivityNoRegistryNoConnect(t *testing.T) {
	var connectCalled bool
	m := &Module{
		cfg:    &ModuleConfig{BrokerURL: "tcp://unreachable:1883"},
		sc:     &mockSignalstoreClient{},
		logger: slogt.New(t),
		connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
			connectCalled = true
			return nil, fmt.Errorf("connection refused")
		},
	}

	ctx := temporalutil.WithClient(context.Background(), &mockTemporalClient{})
	_, err := m.deregisterWorkflowActivity(ctx, deregisterWorkflowArgs{
		WorkflowID: "wf-1",
		RunID:      "run-1",
	})
	if err != nil {
		t.Fatalf("deregisterWorkflowActivity failed: %v", err)
	}
	if connectCalled {
		t.Error("deregisterWorkflowActivity should not connect when registry is nil")
	}
	if m.registry != nil {
		t.Error("registry should remain nil after deregister no-op")
	}
}

func TestDeregisterWorkflowActivityRemovesExistingRegistrySubscriptions(t *testing.T) {
	mqtt := newMockMQTTClient()
	tc := &mockTemporalClient{}
	r := newTestRegistry(t, mqtt, tc, nil)
	m := newModuleWithRegistry(t, r)

	if err := r.register("/topic/a", "wf-1", "run-1", "sig-1"); err != nil {
		t.Fatalf("register /topic/a failed: %v", err)
	}
	if err := r.register("/topic/b", "wf-1", "run-1", "sig-2"); err != nil {
		t.Fatalf("register /topic/b failed: %v", err)
	}
	if err := r.register("/topic/a", "wf-2", "run-2", "sig-3"); err != nil {
		t.Fatalf("register second workflow failed: %v", err)
	}

	_, err := m.deregisterWorkflowActivity(context.Background(), deregisterWorkflowArgs{
		WorkflowID: "wf-1",
		RunID:      "run-1",
	})
	if err != nil {
		t.Fatalf("deregisterWorkflowActivity failed: %v", err)
	}

	if got := r.subscriberCount("/topic/a"); got != 1 {
		t.Fatalf("subscriberCount(/topic/a) = %d, want 1", got)
	}
	if got := r.subscriberCount("/topic/b"); got != 0 {
		t.Fatalf("subscriberCount(/topic/b) = %d, want 0", got)
	}
	if !slices.Contains(mqtt.unsubscribedTopics(), "/topic/b") {
		t.Fatalf("expected /topic/b unsubscribe, got %v", mqtt.unsubscribedTopics())
	}
	if slices.Contains(mqtt.unsubscribedTopics(), "/topic/a") {
		t.Fatalf("did not expect /topic/a unsubscribe while another workflow remains, got %v", mqtt.unsubscribedTopics())
	}
}
