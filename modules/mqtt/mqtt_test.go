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
	"strings"
	"sync/atomic"
	"testing"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	signalstoremod "github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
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
