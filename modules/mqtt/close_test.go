// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"log/slog"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

type closingClient struct {
	*mockMQTTClient
	disconnects int
}

func (c *closingClient) Disconnect(uint) { c.disconnects++ }

func TestCloseRetainsDurableSubscriptions(t *testing.T) {
	ctx := temporalutil.WithClient(t.Context(), &mockTemporalClient{})
	c := &closingClient{mockMQTTClient: newMockMQTTClient()}
	r := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, &mockSignalstoreClient{}, slogt.New(t))
	r.connectFunc = func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
		return c, nil
	}
	if err := r.ensureConnected(ctx); err != nil {
		t.Fatal(err)
	}
	m := &Module{runtime: r}
	for range 2 {
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if c.disconnects != 1 || len(c.unsubscribedTopics()) != 0 {
		t.Fatalf("disconnects=%d, unsubscribed=%v", c.disconnects, c.unsubscribedTopics())
	}
	if err := r.ensureConnected(context.Background()); err == nil {
		t.Fatal("closed application reconnected")
	}
}

func TestCloseUnconnectedModuleDoesNotConnect(t *testing.T) {
	r := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, slogt.New(t))
	m := &Module{runtime: r}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if r.registry != nil {
		t.Fatal("Close initialized a connection")
	}
}
