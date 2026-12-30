// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"testing/synctest"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

type closingClient struct {
	*mockMQTTClient
	disconnects  int
	disconnected chan struct{}
}

func (c *closingClient) Disconnect(uint) {
	c.disconnects++
	if c.disconnected != nil {
		close(c.disconnected)
	}
}

func TestCloseDrainsCallbacksAndRejectsLateDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		defer func() {
			select {
			case <-release:
			default:
				close(release)
			}
		}()
		var signals atomic.Int32
		var returned atomic.Bool
		tc := &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, interface{}) error {
			if signals.Add(1) == 1 {
				close(entered)
				select {
				case <-release:
				case <-t.Context().Done():
					return t.Context().Err()
				}
				returned.Store(true)
			}
			return nil
		}}
		c := &closingClient{mockMQTTClient: newMockMQTTClient(), disconnected: make(chan struct{})}
		r := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, &mockSignalstoreClient{}, slogt.New(t))
		var onConnect pahomqtt.OnConnectHandler
		var handler pahomqtt.MessageHandler
		r.connectFunc = func(_ *ModuleConfig, connected pahomqtt.OnConnectHandler, message pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
			onConnect, handler = connected, message
			return c, nil
		}
		ctx := temporalutil.WithClient(t.Context(), tc)
		if err := r.register(ctx, "/test/close", "workflow", "run", "signal"); err != nil {
			t.Fatal(err)
		}
		firstMessage := &mockMessage{topic: "/test/close", payload: []byte("first")}
		callbackDone := make(chan struct{})
		go func() {
			defer close(callbackDone)
			handler(c, firstMessage)
		}()
		<-entered
		m := &Module{runtime: r}
		closed := make(chan error, 1)
		go func() {
			err := m.Close()
			if !returned.Load() {
				err = fmt.Errorf("Close returned before the in-flight signal: %v", err)
			}
			closed <- err
		}()
		synctest.Wait()
		select {
		case <-c.disconnected:
			t.Fatal("disconnected before the in-flight message was acknowledged")
		default:
		}
		late := &mockMessage{topic: "/test/close", payload: []byte("late")}
		handler(c, late)
		before := c.subscribeCalls
		onConnect(c)
		if signals.Load() != 1 || late.acked.Load() || c.subscribeCalls != before {
			t.Error("closed runtime accepted a late delivery or reconnect callback")
		}
		close(release)
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		<-callbackDone
		if !firstMessage.acked.Load() {
			t.Fatal("in-flight message was not acknowledged before shutdown")
		}
		if err := m.Close(); err != nil || c.disconnects != 1 {
			t.Fatalf("repeated Close: error=%v disconnects=%d", err, c.disconnects)
		}
	})
}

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

func TestCloseWaitsForBufferedSubscriptionDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const topic = "sensors/device/state"
		c := &closingClient{mockMQTTClient: newMockMQTTClient(), disconnected: make(chan struct{})}
		var deliveries int
		tc := &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error {
			select {
			case <-c.disconnected:
				t.Error("buffered message delivered after disconnect")
			default:
			}
			deliveries++
			return nil
		}}
		r, err := newTopicRegistry(nil, tc, nil, slogt.New(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := r.register(topic, "workflow", "run", "signal"); err != nil {
			t.Fatal(err)
		}
		token := &delayedSubscriptionToken{done: make(chan struct{}), mockSubscribeToken: mockSubscribeToken{result: map[string]byte{topic: 1}}}
		c.subscribeFunc = func(string) pahomqtt.Token { return token }
		r.setClient(c)
		r.subscriptionWait = 0
		r.subscribePending()
		msg := &mockMessage{topic: topic, payload: []byte("pending SUBACK")}
		r.messageHandler(c, msg)
		closed := make(chan struct{})
		go func() {
			r.close()
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("shutdown finished before pending subscription delivery")
		default:
		}
		close(token.done)
		<-closed
		if deliveries != 1 || !msg.isAcknowledged() || c.disconnects != 1 {
			t.Fatalf("deliveries=%d ack=%t disconnects=%d; want 1, true, 1", deliveries, msg.isAcknowledged(), c.disconnects)
		}
	})
}
