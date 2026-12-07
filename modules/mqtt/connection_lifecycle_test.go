// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
)

func acceptMQTTTestConnection(listener net.Listener, present bool) (net.Conn, error) {
	conn, acceptErr := listener.Accept()
	if acceptErr != nil {
		return nil, acceptErr
	}
	if deadlineErr := conn.SetDeadline(time.Now().Add(10 * time.Second)); deadlineErr != nil {
		conn.Close()
		return nil, deadlineErr
	}
	if _, readErr := packets.ReadPacket(conn); readErr != nil {
		conn.Close()
		return nil, readErr
	}
	ack := packets.NewControlPacket(packets.Connack).(*packets.ConnackPacket)
	ack.SessionPresent = present
	if writeErr := ack.Write(conn); writeErr != nil {
		conn.Close()
		return nil, writeErr
	}
	return conn, nil
}

func replyMQTTTestSubscription(conn net.Conn, code byte) error {
	packet, readErr := packets.ReadPacket(conn)
	if readErr != nil {
		return readErr
	}
	sub, ok := packet.(*packets.SubscribePacket)
	if !ok {
		return fmt.Errorf("expected SUBSCRIBE, got %T", packet)
	}
	ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
	ack.MessageID = sub.MessageID
	ack.ReturnCodes = []byte{code}
	return ack.Write(conn)
}

func sendMQTTTestPublish(conn net.Conn, topic string, id uint16) error {
	msg := packets.NewControlPacket(packets.Publish).(*packets.PublishPacket)
	msg.TopicName = topic
	msg.Qos = 1
	msg.MessageID = id
	msg.Payload = []byte("marker")
	return msg.Write(conn)
}

func waitMQTTTestEvent(done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		return fmt.Errorf("MQTT test event timed out")
	}
}

func TestPahoReconnectBeforeOnConnectValidation(t *testing.T) {
	for _, code := range []byte{1, 0x80} {
		t.Run(map[byte]string{1: "accepted", 0x80: "rejected"}[code], func(t *testing.T) {
			listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
			if listenErr != nil {
				t.Fatal(listenErr)
			}
			defer listener.Close()
			closeFirst, firstReady, secondReady := make(chan struct{}), make(chan struct{}), make(chan struct{})
			beforeValidation, allowValidation := make(chan struct{}), make(chan struct{})
			brokerDone := make(chan error, 1)
			go func() {
				brokerDone <- func() error {
					first, firstErr := acceptMQTTTestConnection(listener, false)
					if firstErr != nil {
						return firstErr
					}
					defer first.Close()
					if ackErr := replyMQTTTestSubscription(first, 1); ackErr != nil {
						return ackErr
					}
					if waitErr := waitMQTTTestEvent(closeFirst); waitErr != nil {
						return waitErr
					}
					first.Close()
					second, secondErr := acceptMQTTTestConnection(listener, true)
					if secondErr != nil {
						return secondErr
					}
					defer second.Close()
					if publishErr := sendMQTTTestPublish(second, "sensors/device/state", 1); publishErr != nil {
						return publishErr
					}
					if ackErr := replyMQTTTestSubscription(second, code); ackErr != nil {
						return ackErr
					}
					packet, readErr := packets.ReadPacket(second)
					if readErr != nil {
						return readErr
					}
					if ack, ok := packet.(*packets.PubackPacket); !ok || ack.MessageID != 1 {
						return fmt.Errorf("expected PUBACK 1, got %v", packet)
					}
					return nil
				}()
			}()
			var delivered atomic.Int32
			r := newTestRegistry(t, newMockMQTTClient(), &mockTemporalClient{SignalWorkflowFunc: func(context.Context, string, string, string, any) error { delivered.Add(1); return nil }}, nil)
			r.setClient(nil)
			if regErr := r.register("#", "wildcard", "run", "signal"); regErr != nil {
				t.Fatal(regErr)
			}
			var connections atomic.Int32
			connected := func(c pahomqtt.Client) {
				number := connections.Add(1)
				if number == 2 {
					<-allowValidation
				}
				r.setClient(c)
				r.resubscribeAll()
				switch number {
				case 1:
					close(firstReady)
				case 2:
					close(secondReady)
				}
			}
			handler := func(c pahomqtt.Client, msg pahomqtt.Message) { r.messageHandler(c, msg); close(beforeValidation) }
			c, connectErr := defaultConnect(&ModuleConfig{BrokerURL: "tcp://" + listener.Addr().String()}, connected, handler, r.logger, r.beginConnection)
			if connectErr != nil {
				t.Fatal(connectErr)
			}
			defer c.Disconnect(0)
			// Release a blocked callback on failure so the test cannot leak it.
			defer func() {
				select {
				case <-allowValidation:
				default:
					close(allowValidation)
				}
			}()
			awaitSubscription(t, firstReady)
			close(closeFirst)
			awaitSubscription(t, beforeValidation)
			if delivered.Load() != 0 {
				t.Fatal("new connection used previous wildcard acceptance before OnConnect")
			}
			close(allowValidation)
			awaitSubscription(t, secondReady)
			select {
			case brokerErr := <-brokerDone:
				if brokerErr != nil {
					t.Fatal(brokerErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("broker did not receive acknowledgement")
			}
			want := int32(0)
			if code == 1 {
				want = 1
			}
			if delivered.Load() != want {
				t.Fatalf("deliveries=%d, want %d", delivered.Load(), want)
			}
		})
	}
}

func TestPahoPUBACKOrderAcrossFilters(t *testing.T) {
	listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	defer listener.Close()
	seenPending, seenActive := make(chan struct{}), make(chan struct{})
	brokerDone := make(chan error, 1)
	go func() {
		brokerDone <- func() error {
			conn, acceptErr := acceptMQTTTestConnection(listener, false)
			if acceptErr != nil {
				return acceptErr
			}
			defer conn.Close()
			if ackErr := replyMQTTTestSubscription(conn, 1); ackErr != nil {
				return ackErr
			}
			packet, readErr := packets.ReadPacket(conn)
			if readErr != nil {
				return readErr
			}
			sub, ok := packet.(*packets.SubscribePacket)
			if !ok {
				return fmt.Errorf("expected pending SUBSCRIBE, got %T", packet)
			}
			if publishErr := sendMQTTTestPublish(conn, "pending", 1); publishErr != nil {
				return publishErr
			}
			if waitErr := waitMQTTTestEvent(seenPending); waitErr != nil {
				return waitErr
			}
			if publishErr := sendMQTTTestPublish(conn, "active", 2); publishErr != nil {
				return publishErr
			}
			if waitErr := waitMQTTTestEvent(seenActive); waitErr != nil {
				return waitErr
			}
			ack := packets.NewControlPacket(packets.Suback).(*packets.SubackPacket)
			ack.MessageID = sub.MessageID
			ack.ReturnCodes = []byte{1}
			if ackErr := ack.Write(conn); ackErr != nil {
				return ackErr
			}
			for _, id := range []uint16{1, 2} {
				packet, readErr = packets.ReadPacket(conn)
				if readErr != nil {
					return readErr
				}
				if puback, valid := packet.(*packets.PubackPacket); !valid || puback.MessageID != id {
					return fmt.Errorf("expected PUBACK %d, got %v", id, packet)
				}
			}
			return nil
		}()
	}()
	r := newTestRegistry(t, newMockMQTTClient(), &mockTemporalClient{}, nil)
	r.setClient(nil)
	for _, topic := range []string{"active", "pending"} {
		if regErr := r.register(topic, topic, "run", topic); regErr != nil {
			t.Fatal(regErr)
		}
	}
	handler := func(c pahomqtt.Client, msg pahomqtt.Message) {
		r.messageHandler(c, msg)
		if msg.Topic() == "pending" {
			close(seenPending)
		} else {
			close(seenActive)
		}
	}
	c := pahomqtt.NewClient(pahomqtt.NewClientOptions().AddBroker("tcp://" + listener.Addr().String()).SetClientID("ack-order-test").SetAutoReconnect(false).SetAutoAckDisabled(true).SetDefaultPublishHandler(handler))
	token := c.Connect()
	if !token.WaitTimeout(5 * time.Second) {
		t.Fatal("connect timed out")
	}
	if connectErr := token.Error(); connectErr != nil {
		t.Fatal(connectErr)
	}
	defer c.Disconnect(0)
	r.setClient(c)
	if regErr := r.register("active", "active", "run", "active"); regErr != nil {
		t.Fatal(regErr)
	}
	if regErr := r.register("pending", "pending", "run", "pending"); regErr != nil {
		t.Fatal(regErr)
	}
	select {
	case brokerErr := <-brokerDone:
		if brokerErr != nil {
			t.Fatal(brokerErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PUBACK order test stalled")
	}
}
