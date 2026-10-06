// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package gcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/gcpsim"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

type recordingGCPWorker struct {
	worker.Worker
	activities map[string]any
}

func newRecordingGCPWorker() *recordingGCPWorker {
	return &recordingGCPWorker{
		Worker:     worker.NewMockWorker(),
		activities: make(map[string]any),
	}
}

func (w *recordingGCPWorker) RegisterActivity(name string, activity any) {
	w.activities[name] = activity
}

func TestNewModuleDoesNotCreateGCPClientsDuringConstruction(t *testing.T) {
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing.json"))

	config := &ModuleConfig{
		Project: "test-project",
		Zone:    "test-zone",
	}

	if _, err := NewModule(config, worker.NewMockWorker(), nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
}

func TestNewModulePreservesMaintenanceAndConditionalBCMActivities(t *testing.T) {
	for _, tc := range []struct {
		name              string
		bcmModule         *bcm.Module
		wantBCMRegistered bool
	}{
		{name: "without BCM"},
		{name: "with BCM", bcmModule: &bcm.Module{}, wantBCMRegistered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRecordingGCPWorker()
			mod, err := NewModule(&ModuleConfig{Project: "test-project", Zone: "test-zone"}, w, nil, nil, tc.bcmModule, nil, nil)
			if err != nil {
				t.Fatalf("NewModule() error = %v", err)
			}
			if _, ok := w.activities["gcp/get_subblocks_with_maintenance_events"]; !ok {
				t.Error("get_subblocks_with_maintenance_events activity is not registered")
			}
			if mod.getSubblocksWithMaintenanceEventsFn == nil {
				t.Error("domain-maintenance activity dispatcher is nil")
			}
			_, gotBCMRegistered := w.activities["gcp/fetch_bcm_cloud_self_links"]
			if gotBCMRegistered != tc.wantBCMRegistered {
				t.Errorf("fetch_bcm_cloud_self_links registered = %v, want %v", gotBCMRegistered, tc.wantBCMRegistered)
			}
			if gotBCMDispatcher := mod.fetchBCMCloudSelfLinksFn != nil; gotBCMDispatcher != tc.wantBCMRegistered {
				t.Errorf("fetchBCMCloudSelfLinksFn configured = %v, want %v", gotBCMDispatcher, tc.wantBCMRegistered)
			}
		})
	}
}

func TestLazyGCPClientProviderUsesContextAndCachesSuccess(t *testing.T) {
	type contextKey struct{}
	const wantMarker = "activity-context"

	original := &ModuleConfig{
		Project: "test-project",
		Zone:    "test-zone",
	}
	provider := newLazyGCPClientProvider(original)
	original.Project = "changed-after-provider-construction"

	wantClients := &gcpClients{}
	calls := 0
	provider.factory = func(ctx context.Context, config *ModuleConfig) (*gcpClients, error) {
		calls++
		if got := ctx.Value(contextKey{}); got != wantMarker {
			t.Fatalf("factory context marker = %v, want %q", got, wantMarker)
		}
		if config.Project != "test-project" {
			t.Fatalf("factory project = %q, want test-project", config.Project)
		}
		return wantClients, nil
	}

	ctx := context.WithValue(context.Background(), contextKey{}, wantMarker)
	gotClients, err := provider.Clients(ctx)
	if err != nil {
		t.Fatalf("Clients() error = %v", err)
	}
	if gotClients != wantClients {
		t.Fatalf("Clients() = %p, want %p", gotClients, wantClients)
	}

	gotClients, err = provider.Clients(context.Background())
	if err != nil {
		t.Fatalf("cached Clients() error = %v", err)
	}
	if gotClients != wantClients {
		t.Fatalf("cached Clients() = %p, want %p", gotClients, wantClients)
	}
	if calls != 1 {
		t.Fatalf("factory calls = %d, want 1", calls)
	}
}

func TestLazyGCPClientProviderRetriesFailures(t *testing.T) {
	wantClients := &gcpClients{}
	calls := 0
	provider := &lazyGCPClientProvider{
		config: ModuleConfig{
			Project: "test-project",
			Zone:    "test-zone",
		},
		factory: func(context.Context, *ModuleConfig) (*gcpClients, error) {
			calls++
			if calls == 1 {
				return nil, errTestSentinel
			}
			return wantClients, nil
		},
	}

	if _, err := provider.Clients(context.Background()); !errors.Is(err, errTestSentinel) {
		t.Fatalf("first Clients() error = %v, want %v", err, errTestSentinel)
	}
	if provider.clients != nil {
		t.Fatal("provider cached clients after factory failure")
	}

	gotClients, err := provider.Clients(context.Background())
	if err != nil {
		t.Fatalf("retry Clients() error = %v", err)
	}
	if gotClients != wantClients {
		t.Fatalf("retry Clients() = %p, want %p", gotClients, wantClients)
	}
	if calls != 2 {
		t.Fatalf("factory calls = %d, want 2", calls)
	}
}

func TestLazyGCPClientProviderKeepsCachedClientsAfterOperationError(t *testing.T) {
	sim := gcpsim.NewGCPSimulator(slogt.New(t), nil)
	server := httptest.NewServer(sim)
	t.Cleanup(server.Close)

	calls := 0
	provider := &lazyGCPClientProvider{
		config: ModuleConfig{
			Endpoint: server.URL,
			Project:  testProject,
			Zone:     testZone,
		},
		factory: func(ctx context.Context, config *ModuleConfig) (*gcpClients, error) {
			calls++
			return newGCPClients(ctx, config)
		},
	}
	t.Cleanup(func() { _ = provider.clients.Close() })

	ga := &gcpActivities{
		clientProvider: provider,
		config: &ModuleConfig{
			Project: testProject,
			Zone:    testZone,
		},
	}

	var suite testsuite.WorkflowTestSuite
	activityEnv := suite.NewTestActivityEnvironment()
	activityEnv.RegisterActivity(ga.DescribeInstance)

	_, err := activityEnv.ExecuteActivity(ga.DescribeInstance, describeInstanceArgs{InstanceName: "missing-instance"})
	if err == nil {
		t.Fatal("DescribeInstance() succeeded, want SDK operation error")
	}
	if provider.clients == nil {
		t.Fatal("provider cleared cached clients after SDK operation error")
	}

	gotClients, err := provider.Clients(context.Background())
	if err != nil {
		t.Fatalf("cached Clients() error = %v", err)
	}
	if gotClients != provider.clients {
		t.Fatalf("cached Clients() = %p, want provider cache %p", gotClients, provider.clients)
	}
	if calls != 1 {
		t.Fatalf("factory calls = %d, want 1", calls)
	}
}

func TestGCPActivityProviderErrorSurfacesBeforeSDKCall(t *testing.T) {
	ga := &gcpActivities{
		clientProvider: &lazyGCPClientProvider{
			factory: func(context.Context, *ModuleConfig) (*gcpClients, error) {
				return nil, errTestSentinel
			},
		},
		config: &ModuleConfig{
			Project: "test-project",
			Zone:    "test-zone",
		},
	}

	_, err := ga.CheckOperationDone(context.Background(), checkOperationDoneArgs{OperationName: "operation-1"})
	if !errors.Is(err, errTestSentinel) {
		t.Fatalf("CheckOperationDone() error = %v, want %v", err, errTestSentinel)
	}
	if !strings.Contains(err.Error(), "resolving GCP clients") {
		t.Fatalf("CheckOperationDone() error = %q, want provider context", err.Error())
	}
}
