// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"

	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func newTestSignalstoreModule(w worker.Worker) *signalstoremod.Module {
	return signalstoremod.New(&signalstoremod.ModuleConfig{}, w, &mockSignalstoreClient{}, nil, "")
}

func TestNewModuleNoSideEffects(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	w := worker.NewMockWorker()
	m, err := NewModule(cfg, w, newTestSignalstoreModule(w), slogt.New(t))
	if err != nil {
		t.Fatalf("NewModule failed: %v", err)
	}
	if m.registry != nil {
		t.Error("expected registry to be nil after NewModule")
	}
}

func TestNewModuleRequiresSignalstore(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	if _, err := NewModule(cfg, worker.NewMockWorker(), nil, slogt.New(t)); err == nil {
		t.Fatal("expected NewModule to fail without a signalstore module")
	}
}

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
			m := &Module{
				cfg:         &ModuleConfig{BrokerURL: "tcp://test:1883"},
				sc:          sc,
				logger:      slogt.New(t),
				connectFunc: tt.connectFunc(&calls, mock),
			}

			for i, s := range tt.steps {
				err := m.ensureConnected(ctx)
				if (err != nil) != s.wantErr {
					t.Fatalf("step %d: wantErr=%v, got %v", i, s.wantErr, err)
				}
				if (m.registry != nil) != s.wantRegistry {
					t.Fatalf("step %d: wantRegistry=%v, got registry=%v", i, s.wantRegistry, m.registry != nil)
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
			m := &Module{
				cfg:    cfg,
				sc:     &mockSignalstoreClient{},
				logger: slogt.New(t),
				connectFunc: func(config *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
					connectedConfig = config
					return newMockMQTTClient(), nil
				},
			}
			if _, err := m.ensureRegistry(ctx); err != nil {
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
				m := &Module{
					cfg:    &ModuleConfig{BrokerURL: "tcp://broker:1883", MQTTClientID: clientID},
					sc:     &mockSignalstoreClient{getErr: fmt.Errorf("unexpected signalstore read")},
					logger: slogt.New(t),
					connectFunc: func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
						connected = true
						return newMockMQTTClient(), nil
					},
				}
				if _, err := m.ensureRegistry(ctx); err == nil {
					t.Fatal("ensureRegistry() succeeded with invalid tenant identity")
				} else if !strings.Contains(err.Error(), "tenant") {
					t.Fatalf("ensureRegistry() failed before validating tenant identity: %v", err)
				}
				if connected || m.registry != nil {
					t.Errorf("invalid tenant initialized a connection or registry: connected=%v, registry=%v", connected, m.registry != nil)
				}
			})
		}
	}
}

func TestScheduleSpecs(t *testing.T) {
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	w := worker.NewMockWorker()
	m, err := NewModule(cfg, w, newTestSignalstoreModule(w), slogt.New(t))
	if err != nil {
		t.Fatalf("NewModule failed: %v", err)
	}

	specs := m.ScheduleSpecs("test-queue")
	if len(specs) != 1 {
		t.Fatalf("expected 1 schedule spec, got %d", len(specs))
	}

	spec := specs[0]
	if spec.ID != ensureConnectedScheduleID {
		t.Errorf("expected schedule ID %q, got %q", ensureConnectedScheduleID, spec.ID)
	}

	action, ok := spec.Action.(*client.ScheduleWorkflowAction)
	if !ok {
		t.Fatal("expected ScheduleWorkflowAction")
	}
	if action.Workflow != ensureConnectedWorkflowName {
		t.Errorf("expected workflow %q, got %q", ensureConnectedWorkflowName, action.Workflow)
	}
	if action.TaskQueue != "test-queue" {
		t.Errorf("expected task queue %q, got %q", "test-queue", action.TaskQueue)
	}
}

func TestOnMachineStateRegisters(t *testing.T) {
	if !strings.Contains(onMachineStateDoc, "Example:") || !strings.Contains(onMachineStateDoc, "mqtt.on_machine_state") {
		t.Fatal("on_machine_state documentation is missing its Starlark usage example")
	}

	m := &Module{}
	modules := scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("mqtt", scriptrt.ModuleFunc(
			"mqtt module",
			func(s *scriptrt.Session, logger *slog.Logger) scriptrt.StarDict {
				return m.ToStarDict(s, logger)
			},
			m.StarTypes()...,
		)),
	)
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), modules)

	script := `
def handle_machine(machine_id):
    """Handle a machine-state incident.

    Args:
        machine_id: string, the component machine ID.
    """
    pass

wf = register_workflow(handle_machine)
mqtt.on_machine_state("breakfix_machine_state", wf)
`
	session, err := rt.LoadScript(&scriptrt.Script{Name: "test.star", Contents: script})
	if err != nil {
		t.Fatalf("LoadScript() error = %v", err)
	}

	entrypoint, err := session.GetEntrypoint(EntrypointTypeOnMachineState, "breakfix_machine_state")
	if err != nil {
		t.Fatalf("GetEntrypoint() error = %v", err)
	}
	topic, err := scriptrt.GetOptionalEntrypointOpt[string](entrypoint, machineStateTopicOptKey)
	if err != nil {
		t.Fatalf("GetOptionalEntrypointOpt() error = %v", err)
	}
	if topic == nil || *topic != NICOMachineStateTopic {
		t.Fatalf("topic = %v, want %q", topic, NICOMachineStateTopic)
	}
}
