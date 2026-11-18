// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"fmt"
	"testing"

	nexusrpc "github.com/nexus-rpc/sdk-go/nexus"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestInvalidDescriptionsPreventModuleLoading(t *testing.T) {
	cfg := ModuleConfig{Services: []nexuslifecycle.Service{{Endpoint: testEndpoint, Name: testService}}}
	for _, description := range []nexusdiscovery.Description{
		{},
		{ProtocolVersion: 2, Service: testService, Methods: []string{testOperation}},
		{ProtocolVersion: 1, Service: "wrong-service", Methods: []string{testOperation}},
		{ProtocolVersion: 1, Service: testService, Methods: []string{testOperation, testOperation}},
	} {
		t.Run(fmt.Sprint(description), func(t *testing.T) {
			loaded, err := FromDescriptions(worker.NewMockWorker(), cfg, []nexusdiscovery.ServiceDescription{{Endpoint: testEndpoint, Description: description}})
			if err == nil || loaded != nil {
				t.Fatalf("loaded=%v error=%v", loaded, err)
			}
		})
	}
	if _, err := FromDescriptions(worker.NewMockWorker(), cfg, nil); err != nil {
		t.Fatalf("undiscovered service prevented module construction: %v", err)
	}
}

func TestLoadedInterfaceIsImmutableAcrossWorkflowRuns(t *testing.T) {
	cfg := ModuleConfig{Services: []nexuslifecycle.Service{{Endpoint: testEndpoint, Name: testService}}}
	descriptions := []nexusdiscovery.ServiceDescription{{Endpoint: testEndpoint, Description: nexusdiscovery.Description{ProtocolVersion: 1, Service: testService, Methods: []string{testOperation}}}}
	m, err := FromDescriptions(worker.NewMockWorker(), cfg, descriptions)
	if err != nil {
		t.Fatal(err)
	}
	descriptions[0].Methods[0] = "new_method"
	m.checkEndpoint = testModule.checkEndpoint
	for range 2 {
		env := newEnv(t)
		loads, unexpectedCalls := 0, 0
		env.SetOnNexusOperationStartedListener(func(_ string, operation string, _ converter.EncodedValue) {
			if operation == nexusdiscovery.Operation {
				loads++
			}
		})
		get := nexusrpc.NewSyncOperation(testOperation, func(context.Context, map[string]any, nexusrpc.StartOperationOptions) (map[string]any, error) {
			return map[string]any{"ok": true}, nil
		})
		added := nexusrpc.NewSyncOperation("new_method", func(context.Context, map[string]any, nexusrpc.StartOperationOptions) (map[string]any, error) {
			unexpectedCalls++
			return nil, nil
		})
		if err := nexusdiscovery.RegisterService(env, testService, get, added); err != nil {
			t.Fatal(err)
		}
		env.ExecuteWorkflow(func(ctx workflow.Context) error {
			ctx = tenantcontext.WithTenantUUID(ctx, testTenantUUID)
			if _, err := m.call(ctx, validArgs()); err != nil {
				return err
			}
			in := validArgs()
			in.Operation = "new_method"
			if _, err := m.call(ctx, in); err == nil {
				return fmt.Errorf("remote-added method changed loaded interface")
			}
			return nil
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		if loads != 0 || unexpectedCalls != 0 {
			t.Fatalf("discovery calls=%d unexpected dispatches=%d", loads, unexpectedCalls)
		}
	}
}
