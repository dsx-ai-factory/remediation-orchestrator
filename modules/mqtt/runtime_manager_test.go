// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/google/uuid"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestRuntimeManagerIsolation(t *testing.T) {
	manager := NewRuntimeManager()
	tenantID := uuid.New()
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883", MQTTClientID: "test-client"}
	first, err := manager.getOrCreate(tenantID, newRuntime(cfg, nil, nil))
	if err != nil {
		t.Fatalf("create first runtime: %v", err)
	}
	for _, tc := range []struct {
		name    string
		manager *RuntimeManager
		tenant  uuid.UUID
		shared  bool
	}{
		{name: "same tenant and manager", manager: manager, tenant: tenantID, shared: true},
		{name: "different tenant with identical settings", manager: manager, tenant: uuid.New()},
		{name: "different manager with identical tenant", manager: NewRuntimeManager(), tenant: tenantID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.manager.getOrCreate(tc.tenant, newRuntime(cfg, nil, nil))
			if err != nil {
				t.Fatalf("get runtime: %v", err)
			}
			if (got == first) != tc.shared {
				t.Fatalf("runtime shared = %t, want %t", got == first, tc.shared)
			}
		})
	}
}

func TestRuntimeManagerConcurrentAcquisitionAndConnection(t *testing.T) {
	const count = 12
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manager := NewRuntimeManager()
	tenantID := uuid.New()
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	logger := slogt.New(t)
	mqttClient := newMockMQTTClient()
	var connections atomic.Int32
	connectStarted := make(chan struct{})
	releaseConnect := make(chan struct{})
	connect := func(_ *ModuleConfig, _ pahomqtt.OnConnectHandler, _ pahomqtt.MessageHandler, _ *slog.Logger) (pahomqtt.Client, error) {
		if connections.Add(1) == 1 {
			close(connectStarted)
		}
		select {
		case <-releaseConnect:
			return mqttClient, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	type acquisition struct {
		runtime *Runtime
		err     error
	}
	start := make(chan struct{})
	acquired := make(chan acquisition, count)
	connected := make(chan error, count)
	for range count {
		go func() {
			<-start
			candidate := newRuntime(cfg, &mockSignalstoreClient{}, logger)
			candidate.connectFunc = connect
			runtime, err := manager.getOrCreate(tenantID, candidate)
			acquired <- acquisition{runtime, err}
			if err == nil {
				err = runtime.ensureConnected(temporalutil.WithClient(ctx, &mockTemporalClient{}))
			}
			connected <- err
		}()
	}
	close(start)
	var shared *Runtime
	for range count {
		select {
		case got := <-acquired:
			if got.err != nil {
				t.Fatalf("acquire runtime: %v", got.err)
			}
			if shared == nil {
				shared = got.runtime
			} else if got.runtime != shared {
				t.Fatal("concurrent acquisitions returned different runtimes")
			}
		case <-ctx.Done():
			t.Fatal("timed out acquiring runtimes")
		}
	}
	select {
	case <-connectStarted:
	case <-ctx.Done():
		t.Fatal("timed out waiting for broker connection attempt")
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("connection attempts before release = %d, want 1", got)
	}
	close(releaseConnect)
	for range count {
		select {
		case err := <-connected:
			if err != nil {
				t.Fatalf("ensureConnected: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("timed out connecting shared runtime")
		}
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("connection attempts = %d, want 1", got)
	}
}

func TestRuntimeManagerRetainsConfigSnapshot(t *testing.T) {
	manager := NewRuntimeManager()
	tenantID := uuid.New()
	cfg := ModuleConfig{BrokerURL: "tcp://test:1883"}
	original := cfg
	runtime, err := manager.getOrCreate(tenantID, newRuntime(&cfg, nil, nil))
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	cfg.BrokerURL = "tcp://changed:1883"
	if *runtime.cfg != original {
		t.Fatalf("retained configuration = %+v, want original %+v", *runtime.cfg, original)
	}
	again, err := manager.getOrCreate(tenantID, newRuntime(&original, nil, nil))
	if err != nil || again != runtime {
		t.Fatalf("unchanged config runtime = %p, error = %v; want %p", again, err, runtime)
	}
	if changed, changeErr := manager.getOrCreate(tenantID, newRuntime(&cfg, nil, nil)); !errors.Is(changeErr, ErrRuntimeConfigChanged) || changed != nil {
		t.Fatalf("changed config runtime = %p, error = %v; want ErrRuntimeConfigChanged", changed, changeErr)
	}
	again, err = manager.getOrCreate(tenantID, newRuntime(&original, nil, nil))
	if err != nil || again != runtime || *runtime.cfg != original {
		t.Fatalf("rejected configuration changed the retained runtime: got %p, error = %v; want %p", again, err, runtime)
	}
}

func TestRuntimeManagerRejectsInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		manager   *RuntimeManager
		tenant    uuid.UUID
		candidate *Runtime
	}{
		{name: "nil manager", tenant: uuid.New(), candidate: newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, nil)},
		{name: "uninitialized manager", manager: &RuntimeManager{}, tenant: uuid.New(), candidate: newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, nil)},
		{name: "zero tenant", manager: NewRuntimeManager(), candidate: newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, nil)},
		{name: "nil candidate", manager: NewRuntimeManager(), tenant: uuid.New()},
		{name: "nil configuration", manager: NewRuntimeManager(), tenant: uuid.New(), candidate: newRuntime(nil, nil, nil)},
		{name: "invalid configuration", manager: NewRuntimeManager(), tenant: uuid.New(), candidate: newRuntime(&ModuleConfig{}, nil, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime, err := tc.manager.getOrCreate(tc.tenant, tc.candidate); err == nil || runtime != nil {
				t.Fatalf("runtime = %p, error = %v; want rejection", runtime, err)
			}
			if tc.manager != nil && len(tc.manager.runtimes) != 0 {
				t.Fatal("invalid load retained a runtime")
			}
			if tc.manager != nil && tc.manager.runtimes != nil && tc.tenant != uuid.Nil {
				valid := newRuntime(&ModuleConfig{BrokerURL: "tcp://test:1883"}, nil, nil)
				if runtime, err := tc.manager.getOrCreate(tc.tenant, valid); err != nil || runtime != valid {
					t.Fatalf("runtime after valid configuration = %p, error = %v; want %p", runtime, err, valid)
				}
			}
		})
	}
}

func TestRuntimeManagerAcquisitionDoesNotPerformIO(t *testing.T) {
	var connections atomic.Int32
	candidate := newRuntime(&ModuleConfig{
		BrokerURL: "ssl://test:8883", AuthMethod: authMethodNone,
		RootCAPath: t.TempDir() + "/missing.pem",
	}, &mockSignalstoreClient{getErr: fmt.Errorf("unexpected signalstore read")}, slogt.New(t))
	candidate.connectFunc = func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
		connections.Add(1)
		return nil, fmt.Errorf("unexpected broker connection")
	}
	runtime, err := NewRuntimeManager().getOrCreate(uuid.New(), candidate)
	if err != nil {
		t.Fatalf("acquire runtime: %v", err)
	}
	if runtime.initializedRegistry() != nil || connections.Load() != 0 {
		t.Fatal("runtime acquisition initialized broker state")
	}
}

func TestRuntimeManagerReacquisitionCanRetryConnection(t *testing.T) {
	manager := NewRuntimeManager()
	tenantID := uuid.New()
	cfg := &ModuleConfig{BrokerURL: "tcp://test:1883"}
	connectionFailure := errors.New("connection unavailable")
	var connections atomic.Int32
	mqttClient := newMockMQTTClient()
	candidate := newRuntime(cfg, &mockSignalstoreClient{}, slogt.New(t))
	candidate.connectFunc = func(*ModuleConfig, pahomqtt.OnConnectHandler, pahomqtt.MessageHandler, *slog.Logger) (pahomqtt.Client, error) {
		if connections.Add(1) == 1 {
			return nil, connectionFailure
		}
		return mqttClient, nil
	}
	runtime, err := manager.getOrCreate(tenantID, candidate)
	if err != nil {
		t.Fatalf("create runtime: %v", err)
	}
	ctx := temporalutil.WithClient(t.Context(), &mockTemporalClient{})
	if connectionErr := runtime.ensureConnected(ctx); !errors.Is(connectionErr, connectionFailure) {
		t.Fatalf("first connection error = %v, want %v", connectionErr, connectionFailure)
	}
	again, err := manager.getOrCreate(tenantID, newRuntime(cfg, nil, nil))
	if err != nil || again != runtime {
		t.Fatalf("reacquired runtime = %p, error = %v; want %p", again, err, runtime)
	}
	if retryErr := again.ensureConnected(ctx); retryErr != nil {
		t.Fatalf("retry connection: %v", retryErr)
	}
	if connections.Load() != 2 || again.initializedRegistry() == nil {
		t.Fatal("reacquired runtime did not recover the connection")
	}
}
