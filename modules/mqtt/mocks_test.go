// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
)

type mockToken struct {
	err    error
	result map[string]byte
	done   <-chan struct{}
}

func (t *mockToken) Wait() bool                     { return true }
func (t *mockToken) WaitTimeout(time.Duration) bool { return true }
func (t *mockToken) Done() <-chan struct{} {
	if t.done != nil {
		return t.done
	}
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (t *mockToken) Error() error            { return t.err }
func (t *mockToken) Result() map[string]byte { return t.result }

type mockMQTTClient struct {
	pahomqtt.Client

	mu                 sync.Mutex
	subscriptions      map[string]pahomqtt.MessageHandler
	defaultHandler     pahomqtt.MessageHandler
	unsubscribed       []string
	subscribeCalls     int
	subscribeErr       error
	subscribeErrors    map[string]error
	subscribeGrant     *byte
	subscribeToken     pahomqtt.Token
	subscribeStarted   chan struct{}
	unsubscribeErr     error
	unsubscribeToken   pahomqtt.Token
	unsubscribeStarted chan struct{}
}

func newMockMQTTClient() *mockMQTTClient {
	return &mockMQTTClient{
		subscriptions: make(map[string]pahomqtt.MessageHandler),
	}
}

func (m *mockMQTTClient) Subscribe(topic string, qos byte, callback pahomqtt.MessageHandler) pahomqtt.Token {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.subscribeCalls++
	if m.subscribeToken != nil {
		if m.subscribeStarted != nil {
			close(m.subscribeStarted)
		}
		return m.subscribeToken
	}
	if err := m.subscribeErrors[topic]; err != nil {
		return &mockToken{err: err}
	}
	if m.subscribeErr != nil {
		return &mockToken{err: m.subscribeErr}
	}
	grant := qos
	if m.subscribeGrant != nil {
		grant = *m.subscribeGrant
	}
	if grant <= 2 {
		m.subscriptions[topic] = callback
	}
	return &mockToken{result: map[string]byte{topic: grant}}
}

func (m *mockMQTTClient) Unsubscribe(topics ...string) pahomqtt.Token {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unsubscribeToken != nil {
		if m.unsubscribeStarted != nil {
			close(m.unsubscribeStarted)
		}
		return m.unsubscribeToken
	}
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

	msg := &mockMessage{topic: topic, payload: []byte(payload)}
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
}

func (m *mockMessage) Duplicate() bool   { return false }
func (m *mockMessage) Qos() byte         { return 1 }
func (m *mockMessage) Retained() bool    { return false }
func (m *mockMessage) Topic() string     { return m.topic }
func (m *mockMessage) MessageID() uint16 { return 0 }
func (m *mockMessage) Payload() []byte   { return m.payload }
func (m *mockMessage) Ack()              { m.acked.Store(true) }
func (m *mockMessage) isAcknowledged() bool {
	return m.acked.Load()
}

type mockTemporalClient struct {
	client.Client

	AdmitFunc                     func(ctx context.Context, workflowID string, message forwardingMessage, options client.StartWorkflowOptions) error
	DescribeWorkflowExecutionFunc func(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
}

type mockWithStartOperation struct {
	options      client.StartWorkflowOptions
	workflowType any
}

func (*mockWithStartOperation) Get(context.Context) (client.WorkflowRun, error) {
	return nil, nil
}

func (m *mockTemporalClient) NewWithStartWorkflowOperation(options client.StartWorkflowOptions, workflowType any, _ ...any) client.WithStartWorkflowOperation {
	return &mockWithStartOperation{options: options, workflowType: workflowType}
}

type mockUpdateHandle struct{ err error }

func (*mockUpdateHandle) WorkflowID() string               { return "" }
func (*mockUpdateHandle) RunID() string                    { return "" }
func (*mockUpdateHandle) UpdateID() string                 { return "" }
func (h *mockUpdateHandle) Get(context.Context, any) error { return h.err }

func (m *mockTemporalClient) UpdateWithStartWorkflow(ctx context.Context, options client.UpdateWithStartWorkflowOptions) (client.WorkflowUpdateHandle, error) {
	start := options.StartWorkflowOperation.(*mockWithStartOperation)
	args := options.UpdateOptions.Args
	if len(args) != 1 || options.UpdateOptions.UpdateName != forwarderUpdateName || start.workflowType != forwarderWorkflowName || options.UpdateOptions.WaitForStage != client.WorkflowUpdateStageCompleted {
		return nil, fmt.Errorf("unexpected MQTT admission: %+v", options.UpdateOptions)
	}
	message, ok := args[0].(forwardingMessage)
	if !ok {
		return nil, fmt.Errorf("unexpected MQTT message: %T", args[0])
	}
	var err error
	if m.AdmitFunc != nil {
		err = m.AdmitFunc(ctx, options.UpdateOptions.WorkflowID, message, start.options)
	}
	return &mockUpdateHandle{err: err}, nil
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
	getErrFor func() error
	removeErr error
	onGet     func(context.Context)
	onRemove  func(context.Context)
}

func (m *mockSignalstoreClient) Count(context.Context, ...signalstore.GetOption) (int, error) {
	return len(m.signals), nil
}

func (m *mockSignalstoreClient) Create(context.Context, string, string, string, map[string]any) (string, error) {
	return "", nil
}

func (m *mockSignalstoreClient) Get(ctx context.Context, _ ...signalstore.GetOption) ([]signalstore.Signal, error) {
	if m.onGet != nil {
		m.onGet(ctx)
	}
	signals := slices.Clone(m.signals)
	if m.getErrFor != nil {
		return signals, m.getErrFor()
	}
	return signals, m.getErr
}

func (m *mockSignalstoreClient) Kinds(context.Context, ...signalstore.GetOption) ([]string, error) {
	return nil, nil
}

func (m *mockSignalstoreClient) Remove(ctx context.Context, name string) error {
	if m.onRemove != nil {
		m.onRemove(ctx)
	}
	m.removed = append(m.removed, name)
	if m.removeErr == nil {
		m.signals = slices.DeleteFunc(m.signals, func(sig signalstore.Signal) bool {
			return sig.ID.String() == name
		})
	}
	return m.removeErr
}

func (m *mockSignalstoreClient) Mark(context.Context, string) error  { return nil }
func (m *mockSignalstoreClient) Reset(context.Context, string) error { return nil }
