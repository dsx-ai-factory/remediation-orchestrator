// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	enums "go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestEnsureConnected(t *testing.T) {
	type step struct {
		wantErr      bool
		wantRegistry bool
	}

	tests := []struct {
		name          string
		connectFunc   func(calls *atomic.Int32, mock *mockMQTTClient) func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error)
		signalstore   *mockSignalstoreClient
		steps         []step
		wantConnCalls int32
	}{
		{
			name: "lazy init",
			connectFunc: func(calls *atomic.Int32, mock *mockMQTTClient) func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
				return func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					calls.Add(1)
					return mock, nil
				}
			},
			steps:         []step{{wantErr: false, wantRegistry: true}},
			wantConnCalls: 1,
		},
		{
			name: "retry on failure",
			connectFunc: func(calls *atomic.Int32, mock *mockMQTTClient) func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
				return func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					n := calls.Add(1)
					if n == 1 {
						return nil, fmt.Errorf("broker temporarily down")
					}
					return mock, nil
				}
			},
			steps: []step{
				{wantErr: true, wantRegistry: false},
				{wantErr: false, wantRegistry: true},
			},
			wantConnCalls: 2,
		},
		{
			name: "idempotent after success",
			connectFunc: func(calls *atomic.Int32, mock *mockMQTTClient) func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
				return func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					calls.Add(1)
					return mock, nil
				}
			},
			steps: []step{
				{wantErr: false, wantRegistry: true},
				{wantErr: false, wantRegistry: true},
			},
			wantConnCalls: 1,
		},
		{
			name: "rebuild failure returns error",
			connectFunc: func(calls *atomic.Int32, mock *mockMQTTClient) func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
				return func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					calls.Add(1)
					return mock, nil
				}
			},
			signalstore:   &mockSignalstoreClient{getErr: fmt.Errorf("signalstore unreachable")},
			steps:         []step{{wantErr: true, wantRegistry: false}},
			wantConnCalls: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := temporalutil.WithClient(context.Background(), &mockTemporalClient{})
			var calls atomic.Int32
			mock := newMockMQTTClient()
			sc := tt.signalstore
			if sc == nil {
				sc = &mockSignalstoreClient{}
			}
			runtime := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, sc, slogt.New(t))
			runtime.connectFunc = tt.connectFunc(&calls, mock)

			for i, s := range tt.steps {
				err := runtime.ensureConnected(ctx)
				if (err != nil) != s.wantErr {
					t.Fatalf("step %d: wantErr=%v, got %v", i, s.wantErr, err)
				}
				if (runtime.registry != nil) != s.wantRegistry {
					t.Fatalf("step %d: wantRegistry=%v, got registry=%v", i, s.wantRegistry, runtime.registry != nil)
				}
			}
			if calls.Load() != tt.wantConnCalls {
				t.Errorf("expected %d connectFunc calls, got %d", tt.wantConnCalls, calls.Load())
			}
		})
	}
}

func TestEnsureRegistryClientID(t *testing.T) {
	const tenantA = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa"
	const tenantB = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"
	sharedConfig := &ModuleConfig{
		BrokerURL:        "tcp://broker:1883",
		AuthMethod:       authMethodOAuth2,
		SSATokenURL:      "https://auth.example.com/token",
		ClientID:         "oauth-client",
		Scope:            "custom-scope",
		ClientSecretPath: "/var/run/secrets/mqtt-client",
		RootCAPath:       "/etc/ssl/certs/mqtt-ca.pem",
	}
	tests := []struct {
		name         string
		tenantUUID   string
		tenantID     string
		actorUUID    string
		clientID     string
		wantClientID string
	}{
		{name: "static without tenant", wantClientID: "maestro-mqtt"},
		{name: "default tenant", tenantUUID: tenant.DefaultTenantUUID.String(), tenantID: tenant.DefaultTenantID, wantClientID: "maestro-mqtt"},
		{name: "tenant A", tenantUUID: tenantA, tenantID: "tenant-a", wantClientID: "maestro-mqtt-" + tenantA},
		{name: "tenant B with same configuration", tenantUUID: tenantB, tenantID: "tenant-b", wantClientID: "maestro-mqtt-" + tenantB},
		{name: "tenant A after restart", tenantUUID: tenantA, tenantID: "tenant-a", wantClientID: "maestro-mqtt-" + tenantA},
		{name: "explicit ID", tenantUUID: tenantA, tenantID: "tenant-a", clientID: "custom-client", wantClientID: "custom-client"},
		{name: "actor identity without tenant header", actorUUID: tenantA, wantClientID: "maestro-mqtt-" + tenantA},
		{name: "actor identity takes precedence", tenantUUID: tenantB, tenantID: "tenant-b", actorUUID: tenantA, wantClientID: "maestro-mqtt-" + tenantA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := sharedConfig
			if tt.clientID != "" {
				copyConfig := *sharedConfig
				copyConfig.MQTTClientID = tt.clientID
				cfg = &copyConfig
			}
			originalConfig := *cfg
			ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tt.tenantUUID)
			ctx = tenantcontext.WithTenantIDInContext(ctx, tt.tenantID)
			if tt.actorUUID != "" {
				ctx = identity.WithIdentity(ctx, identity.ForUser("test-user", "").WithTenant(identity.TenantIdentity{
					TenantUUID: tt.actorUUID,
					TenantID:   "tenant-a",
				}))
			}
			ctx = temporalutil.WithClient(ctx, &mockTemporalClient{})
			var connectedConfig *ModuleConfig
			runtime := &Runtime{
				cfg:    cfg,
				sc:     &mockSignalstoreClient{},
				logger: slogt.New(t),
				connectFunc: func(config *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					connectedConfig = config
					return newMockMQTTClient(), nil
				},
			}
			if _, err := runtime.ensureRegistry(ctx); err != nil {
				t.Fatalf("ensureRegistry() error = %v", err)
			}
			if connectedConfig == nil {
				t.Fatal("ensureRegistry() did not connect")
			}
			wantConfig := originalConfig
			wantConfig.MQTTClientID = tt.wantClientID
			if *connectedConfig != wantConfig {
				t.Errorf("connection configuration = %+v, want %+v", *connectedConfig, wantConfig)
			}
			if *cfg != originalConfig {
				t.Errorf("source configuration changed: got %+v, want %+v", *cfg, originalConfig)
			}
			if connectedConfig == cfg {
				t.Error("connection received the shared source configuration")
			}
		})
	}
}

func TestEnsureRegistryRejectsInvalidTenant(t *testing.T) {
	tests := []struct {
		name       string
		tenantUUID string
		tenantID   string
	}{
		{name: "malformed UUID", tenantUUID: "invalid", tenantID: "tenant-a"},
		{name: "zero UUID", tenantUUID: "00000000-0000-0000-0000-000000000000", tenantID: "tenant-a"},
		{name: "nondefault tenant without UUID", tenantID: "tenant-a"},
	}
	for _, tt := range tests {
		for _, clientID := range []string{"", "explicit-client"} {
			t.Run(tt.name+"/client_id="+clientID, func(t *testing.T) {
				ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tt.tenantUUID)
				ctx = tenantcontext.WithTenantIDInContext(ctx, tt.tenantID)
				ctx = temporalutil.WithClient(ctx, &mockTemporalClient{})
				connected := false
				runtime := &Runtime{
					cfg:    &ModuleConfig{BrokerURL: "tcp://broker:1883", MQTTClientID: clientID},
					sc:     &mockSignalstoreClient{getErr: fmt.Errorf("unexpected signalstore read")},
					logger: slogt.New(t),
					connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
						connected = true
						return newMockMQTTClient(), nil
					},
				}
				if _, err := runtime.ensureRegistry(ctx); err == nil {
					t.Fatal("ensureRegistry() succeeded with invalid tenant identity")
				} else if !strings.Contains(err.Error(), "tenant") {
					t.Fatalf("ensureRegistry() failed before validating tenant identity: %v", err)
				}
				if connected || runtime.registry != nil {
					t.Errorf("invalid tenant initialized a connection or registry: connected=%v, registry=%v", connected, runtime.registry != nil)
				}
			})
		}
	}
}

func TestRuntimeCallbacksRestoreSubscriptionsAndDeliverMessages(t *testing.T) {
	const topic = "/test/callbacks"
	signalID := uuid.New()
	sc := &mockSignalstoreClient{signals: []signalstore.Signal{{
		ID:         signalID,
		Kind:       signalKind,
		WorkflowID: "wf-1",
		RunID:      "run-1",
		Metadata:   map[string]any{"topic": topic},
	}}}
	type deliveredMessage struct {
		workflowID string
		runID      string
		signalName string
		payload    string
	}
	var delivered []deliveredMessage
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return &workflowservice.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING},
			}, nil
		},
		SignalWorkflowFunc: func(_ context.Context, workflowID, runID, signalName string, arg any) error {
			payload, ok := arg.(string)
			if !ok {
				return fmt.Errorf("unexpected signal payload type %T", arg)
			}
			delivered = append(delivered, deliveredMessage{workflowID, runID, signalName, payload})
			return nil
		},
	}
	mqttClient := newMockMQTTClient()
	var onReconnect pahomqtt.OnConnectHandler
	duringConnect := &mockMessage{topic: topic, payload: []byte("during connect")}
	runtime := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, sc, slogt.New(t))
	runtime.connectFunc = func(_ *ModuleConfig, onConnect pahomqtt.OnConnectHandler, defaultHandler pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
		onReconnect = onConnect
		mqttClient.defaultHandler = defaultHandler
		// Persistent sessions can deliver buffered messages before Connect returns.
		onConnect(mqttClient)
		defaultHandler(mqttClient, duringConnect)
		return mqttClient, nil
	}
	if err := runtime.ensureConnected(temporalutil.WithClient(t.Context(), tc)); err != nil {
		t.Fatalf("ensureConnected: %v", err)
	}
	if !duringConnect.isAcknowledged() {
		t.Fatal("message delivered during connect was not acknowledged")
	}
	if got := mqttClient.subscribedTopics(); !reflect.DeepEqual(got, []string{topic}) {
		t.Fatalf("initial subscriptions = %v, want [%s]", got, topic)
	}
	if mqttClient.subscribeCalls != 1 {
		t.Fatalf("initial Subscribe calls = %d, want 1", mqttClient.subscribeCalls)
	}

	mqttClient.mu.Lock()
	mqttClient.subscriptions = make(map[string]pahomqtt.MessageHandler)
	mqttClient.mu.Unlock()
	onReconnect(mqttClient)
	if got := mqttClient.subscribedTopics(); !reflect.DeepEqual(got, []string{topic}) {
		t.Fatalf("reconnect subscriptions = %v, want [%s]", got, topic)
	}
	if mqttClient.subscribeCalls != 2 {
		t.Fatalf("Subscribe calls after reconnect = %d, want 2", mqttClient.subscribeCalls)
	}
	afterReconnect := mqttClient.simulateMessage(topic, "after reconnect")
	if !afterReconnect.isAcknowledged() {
		t.Fatal("message delivered after reconnect was not acknowledged")
	}
	want := []deliveredMessage{
		{"wf-1", "run-1", signalID.String(), "during connect"},
		{"wf-1", "run-1", signalID.String(), "after reconnect"},
	}
	if !reflect.DeepEqual(delivered, want) {
		t.Fatalf("delivered messages = %+v, want %+v", delivered, want)
	}
}

func TestRuntimeRejectsRestoredWildcardDuringConnect(t *testing.T) {
	const topic = "sensors/device/state"
	wildcardID, allowedID := uuid.New(), uuid.New()
	sc := &mockSignalstoreClient{signals: []signalstore.Signal{
		{ID: wildcardID, Kind: signalKind, WorkflowID: "wildcard", RunID: "run", Metadata: map[string]any{"topic": "#"}},
		{ID: allowedID, Kind: signalKind, WorkflowID: "allowed", RunID: "run", Metadata: map[string]any{"topic": topic}},
	}}
	var delivered []string
	tc := &mockTemporalClient{
		DescribeWorkflowExecutionFunc: func(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
			return &workflowservice.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{Status: enums.WORKFLOW_EXECUTION_STATUS_RUNNING},
			}, nil
		},
		SignalWorkflowFunc: func(_ context.Context, workflowID, _, _ string, _ any) error {
			delivered = append(delivered, workflowID)
			return nil
		},
	}
	mqttClient := newMockMQTTClient()
	mqttClient.subscribeResults = map[string]map[string]byte{"#": {"#": 0x80}}
	runtime := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, sc, slogt.New(t))
	runtime.connectFunc = func(_ *ModuleConfig, onConnect pahomqtt.OnConnectHandler, handler pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
		mqttClient.defaultHandler = handler
		onConnect(mqttClient)
		mqttClient.simulateMessage(topic, "buffered marker")
		return mqttClient, nil
	}
	if err := runtime.ensureConnected(temporalutil.WithClient(t.Context(), tc)); err != nil {
		t.Fatal(err)
	}
	mqttClient.simulateMessage(topic, "marker after connect")
	if !reflect.DeepEqual(delivered, []string{"allowed", "allowed"}) {
		t.Fatalf("deliveries = %v, want only allowed subscription during and after connect", delivered)
	}
}
