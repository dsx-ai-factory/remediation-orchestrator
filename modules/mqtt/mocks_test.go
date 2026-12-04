// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
)

type mockToken struct {
	err error
}

func (t *mockToken) Wait() bool                     { return true }
func (t *mockToken) WaitTimeout(time.Duration) bool { return true }
func (t *mockToken) Done() <-chan struct{}          { ch := make(chan struct{}); close(ch); return ch }
func (t *mockToken) Error() error                   { return t.err }

type mockSubscribeToken struct {
	mockToken
	result map[string]byte
}

func (t *mockSubscribeToken) Result() map[string]byte { return t.result }

type mockMQTTClient struct {
	pahomqtt.Client

	mu               sync.Mutex
	subscriptions    map[string]pahomqtt.MessageHandler
	defaultHandler   pahomqtt.MessageHandler
	unsubscribed     []string
	subscribeCalls   int
	subscribeErr     error
	subscribeFunc    func(string) pahomqtt.Token
	subscribeResults map[string]map[string]byte
	unsubscribeErr   error
}

func newMockMQTTClient() *mockMQTTClient {
	return &mockMQTTClient{
		subscriptions: make(map[string]pahomqtt.MessageHandler),
	}
}

func (m *mockMQTTClient) Subscribe(topic string, qos byte, callback pahomqtt.MessageHandler) pahomqtt.Token {
	if m.subscribeFunc != nil {
		return m.subscribeFunc(topic)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeCalls++
	if m.subscribeErr != nil {
		return &mockToken{err: m.subscribeErr}
	}
	result, ok := m.subscribeResults[topic]
	if !ok {
		result = map[string]byte{topic: qos}
	}
	if code, exists := result[topic]; exists && code <= 2 {
		m.subscriptions[topic] = callback
	}
	return &mockSubscribeToken{result: result}
}

func (m *mockMQTTClient) Unsubscribe(topics ...string) pahomqtt.Token {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unsubscribeErr != nil {
		return &mockToken{err: m.unsubscribeErr}
	}
	for _, t := range topics {
		delete(m.subscriptions, t)
		m.unsubscribed = append(m.unsubscribed, t)
	}
	return &mockToken{}
}

func (m *mockMQTTClient) IsConnected() bool      { return true }
func (m *mockMQTTClient) IsConnectionOpen() bool { return true }

func (m *mockMQTTClient) subscribedTopics() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []string
	for k := range m.subscriptions {
		out = append(out, k)
	}
	return out
}

func (m *mockMQTTClient) unsubscribedTopics() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]string, len(m.unsubscribed))
	copy(out, m.unsubscribed)
	return out
}

func (m *mockMQTTClient) simulateMessage(topic, payload string) *mockMessage {
	m.mu.Lock()
	defaultHandler := m.defaultHandler
	matched := false
	var handlers []pahomqtt.MessageHandler
	for pattern, handler := range m.subscriptions {
		if !mqttTopicMatch(pattern, topic) {
			continue
		}
		matched = true
		if handler != nil {
			handlers = append(handlers, handler)
		}
	}
	m.mu.Unlock()

	msg := &mockMessage{topic: topic, payload: []byte(payload), ackDone: make(chan struct{})}
	if matched && defaultHandler != nil {
		defaultHandler(m, msg)
		return msg
	}
	for _, handler := range handlers {
		handler(m, msg)
	}
	return msg
}

type mockMessage struct {
	topic   string
	payload []byte
	acked   atomic.Bool
	ackDone chan struct{}
}

func (m *mockMessage) Duplicate() bool   { return false }
func (m *mockMessage) Qos() byte         { return 1 }
func (m *mockMessage) Retained() bool    { return false }
func (m *mockMessage) Topic() string     { return m.topic }
func (m *mockMessage) MessageID() uint16 { return 0 }
func (m *mockMessage) Payload() []byte   { return m.payload }
func (m *mockMessage) Ack() {
	if m.acked.CompareAndSwap(false, true) && m.ackDone != nil {
		close(m.ackDone)
	}
}

func (m *mockMessage) isAcknowledged() bool {
	return m.acked.Load()
}

type mockTemporalClient struct {
	client.Client

	SignalWorkflowFunc            func(ctx context.Context, workflowID, runID, signalName string, arg interface{}) error
	DescribeWorkflowExecutionFunc func(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
}

func (m *mockTemporalClient) SignalWorkflow(ctx context.Context, workflowID, runID, signalName string, arg interface{}) error {
	if m.SignalWorkflowFunc != nil {
		return m.SignalWorkflowFunc(ctx, workflowID, runID, signalName, arg)
	}
	return nil
}

func (m *mockTemporalClient) DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	if m.DescribeWorkflowExecutionFunc != nil {
		return m.DescribeWorkflowExecutionFunc(ctx, workflowID, runID)
	}
	return nil, nil
}

type mockSignalstoreClient struct {
	signals   []signalstore.Signal
	removed   []string
	getErr    error
	removeErr error
}

func (m *mockSignalstoreClient) Count(context.Context, ...signalstore.GetOption) (int, error) {
	return len(m.signals), nil
}

func (m *mockSignalstoreClient) Create(context.Context, string, string, string, map[string]any) (string, error) {
	return "", nil
}

func (m *mockSignalstoreClient) Get(_ context.Context, _ ...signalstore.GetOption) ([]signalstore.Signal, error) {
	return m.signals, m.getErr
}

func (m *mockSignalstoreClient) Kinds(context.Context, ...signalstore.GetOption) ([]string, error) {
	return nil, nil
}

func (m *mockSignalstoreClient) Remove(_ context.Context, name string) error {
	m.removed = append(m.removed, name)
	return m.removeErr
}

func (m *mockSignalstoreClient) Mark(context.Context, string) error  { return nil }
func (m *mockSignalstoreClient) Reset(context.Context, string) error { return nil }
