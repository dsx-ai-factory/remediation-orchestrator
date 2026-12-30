// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

type delayedSubscriptionToken struct {
	mockSubscribeToken
	done chan struct{}
}

func (t *delayedSubscriptionToken) Done() <-chan struct{} { return t.done }

func awaitSubscription(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("subscription processing stalled")
	}
}

func TestSubscriptionDoesNotBlockIncomingMessages(t *testing.T) {
	const topic = "sensors/device/state"
	c := newMockMQTTClient()
	var deliveries int
	tc := &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error { deliveries++; return nil }}
	r := newTestRegistry(t, c, tc, nil)
	msg := &mockMessage{topic: topic, payload: []byte("before SUBACK"), ackDone: make(chan struct{})}
	c.subscribeFunc = func(string) pahomqtt.Token {
		// Model an ordered callback that must return before Paho can read SUBACK.
		r.messageHandler(c, msg)
		return &mockSubscribeToken{result: map[string]byte{topic: 1}}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := r.register(topic, "workflow", "run", "signal"); err != nil {
			t.Errorf("register: %v", err)
		}
	}()
	awaitSubscription(t, done)
	awaitSubscription(t, msg.ackDone)
	if deliveries != 1 || !msg.isAcknowledged() {
		t.Fatalf("deliveries=%d ack=%t; want 1 and true", deliveries, msg.isAcknowledged())
	}
}

func TestRestoredMessagesBeforeValidation(t *testing.T) {
	for _, code := range []byte{1, 0x80} {
		t.Run(map[byte]string{1: "accepted", 0x80: "rejected"}[code], func(t *testing.T) {
			const topic = "sensors/device/state"
			c := newMockMQTTClient()
			var deliveries int
			r := newTestRegistry(t, c, &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error { deliveries++; return nil }}, nil)
			r.setClient(nil)
			if err := r.register(topic, "workflow", "run", "signal"); err != nil {
				t.Fatal(err)
			}
			msg := &mockMessage{topic: topic, payload: []byte("buffered"), ackDone: make(chan struct{})}
			r.messageHandler(nil, msg)
			if msg.isAcknowledged() || deliveries != 0 {
				t.Fatal("message processed before validation")
			}
			c.subscribeResults = map[string]map[string]byte{topic: {topic: code}}
			r.setClient(c)
			r.subscribePending()
			awaitSubscription(t, msg.ackDone)
			want := 0
			if code == 1 {
				want = 1
			}
			if deliveries != want || !msg.isAcknowledged() {
				t.Fatalf("deliveries=%d ack=%t; want %d and true", deliveries, msg.isAcknowledged(), want)
			}
		})
	}
}

func TestLateSUBACK(t *testing.T) {
	for _, mode := range []string{"accepted", "rejected", "client changed", "reconnected", "removed", "new acceptance"} {
		t.Run(mode, func(t *testing.T) {
			const topic = "sensors/device/state"
			c := newMockMQTTClient()
			var deliveries int
			r := newTestRegistry(t, c, &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error { deliveries++; return nil }}, nil)
			r.setClient(nil)
			if err := r.register(topic, "workflow", "run", "signal"); err != nil {
				t.Fatal(err)
			}
			r.setClient(c)
			r.subscriptionWait = time.Nanosecond
			token := &delayedSubscriptionToken{done: make(chan struct{}), mockSubscribeToken: mockSubscribeToken{result: map[string]byte{topic: 1}}}
			if mode == "rejected" || mode == "new acceptance" {
				token.result[topic] = 0x80
			}
			started := make(chan struct{})
			c.subscribeFunc = func(string) pahomqtt.Token { close(started); return token }
			r.subscribePending()
			awaitSubscription(t, started)
			r.mu.RLock()
			attempt := r.attempts[topic]
			active := r.activeTopics[topic]
			r.mu.RUnlock()
			if attempt == nil || active {
				t.Fatal("timed-out attempt must remain pending and inactive")
			}
			msg := &mockMessage{topic: topic, payload: []byte("waiting for late reply"), ackDone: make(chan struct{})}
			r.messageHandler(c, msg)
			switch mode {
			case "client changed":
				r.setClient(newMockMQTTClient())
			case "new acceptance":
				r.setClient(newMockMQTTClient())
				msg = &mockMessage{topic: topic, payload: []byte("broker replay"), ackDone: make(chan struct{})}
				r.messageHandler(nil, msg)
				r.subscriptionWait = subscribeTimeout
				r.subscribePending()
			case "reconnected":
				r.beginConnection()
			case "removed":
				r.deregister("signal")
			}
			close(token.done)
			awaitSubscription(t, attempt.done)
			if mode == "accepted" || mode == "rejected" || mode == "new acceptance" {
				awaitSubscription(t, msg.ackDone)
			}
			r.mu.RLock()
			active = r.activeTopics[topic]
			r.mu.RUnlock()
			want := 0
			if mode == "accepted" || mode == "new acceptance" {
				want = 1
			}
			if deliveries != want || active != (mode == "accepted" || mode == "new acceptance") {
				t.Fatalf("deliveries=%d active=%t; mode=%s", deliveries, active, mode)
			}
			if (mode == "accepted" || mode == "rejected") && !msg.isAcknowledged() {
				t.Fatal("settled message was not acknowledged")
			}
		})
	}
}

func TestSubscriptionWithPahoBufferedPackets(t *testing.T) {
	const topic = "sensors/device/state"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	brokerDone := make(chan error, 1)
	go func() {
		brokerDone <- func() error {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return acceptErr
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return err
			}
			if _, err := packets.ReadPacket(conn); err != nil {
				return err
			}
			ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
			if err := ack.Write(conn); err != nil {
				return err
			}
			packet, err := packets.ReadPacket(conn)
			if err != nil {
				return err
			}
			subscribe, ok := packet.(*packets.SubscribePacket)
			if !ok {
				return fmt.Errorf("expected SUBSCRIBE, got %T", packet)
			}
			// Enough ordered callbacks to expose Paho's unbuffered forwarding stages.
			for i := 1; i <= 4; i++ {
				publish := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
				publish.TopicName = topic
				publish.Qos = 1
				publish.MessageID = uint16(i)
				publish.Payload = []byte(fmt.Sprintf("marker-%d", i))
				if err := publish.Write(conn); err != nil {
					return err
				}
			}
			suback := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			suback.MessageID = subscribe.MessageID
			suback.ReturnCodes = []byte{1}
			if err := suback.Write(conn); err != nil {
				return err
			}
			for i := 0; i < 4; i++ {
				packet, err := packets.ReadPacket(conn)
				if err != nil {
					return err
				}
				if _, ok := packet.(*packets.PubackPacket); !ok {
					return fmt.Errorf("expected PUBACK, got %T", packet)
				}
			}
			return nil
		}()
	}()
	delivered := make(chan string, 4)
	r := newTestRegistry(t, newMockMQTTClient(), &mockTemporalClient{SignalWorkflowFunc: func(_ context.Context, _, _, _ string, payload any) error { delivered <- payload.(string); return nil }}, nil)
	r.setClient(nil)
	if err := r.register(topic, "workflow", "run", "signal"); err != nil {
		t.Fatal(err)
	}
	c := pahomqtt.NewClient(pahomqtt.NewClientOptions().AddBroker("tcp://" + listener.Addr().String()).SetClientID("buffered-subscription-test").SetProtocolVersion(4).SetCleanSession(false).SetAutoReconnect(false).SetAutoAckDisabled(true).SetDefaultPublishHandler(r.messageHandler))
	token := c.Connect()
	if !token.WaitTimeout(5 * time.Second) {
		t.Fatal("connect timed out")
	}
	if err := token.Error(); err != nil {
		t.Fatal(err)
	}
	defer c.Disconnect(0)
	r.setClient(c)
	r.subscribePending()
	select {
	case err := <-brokerDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("buffered packets blocked SUBACK or PUBACK processing")
	}
	markers := map[string]bool{}
	for i := 0; i < 4; i++ {
		select {
		case marker := <-delivered:
			if want := fmt.Sprintf("marker-%d", i+1); marker != want {
				t.Errorf("message %d = %q, want %q", i, marker, want)
			}
			markers[marker] = true
		default:
			t.Fatal("acknowledged message was not delivered")
		}
	}
	if len(markers) != 4 {
		t.Fatalf("unique markers=%d, want 4", len(markers))
	}
}
