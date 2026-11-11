// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package noderegistry

import (
	"testing"

	"go.opentelemetry.io/otel/metric/noop"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// constructRegistered builds noderegistry through its registered constructor
// with the given cluster ID on the infra's Config.
func constructRegistered(t *testing.T, clusterID string) *Module {
	t.Helper()
	r, ok := modules.LookupConstruct("noderegistry")
	if !ok {
		t.Fatal("noderegistry is not registered")
	}
	infra := modules.NoopInfra()
	infra.Config.ClusterID = clusterID
	w := worker.NewMockWorker()
	l := modules.NewLoader(modules.ModuleSpec{Name: "metrics", Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
		return modules.ModuleFeatures{Name: "metrics", Module: metrics.NewModule(w, noop.NewMeterProvider(), "dc1", infra.Logger)}, nil
	}})
	built, err := r.Construct(&ModuleConfig{}, l, infra, w)
	if err != nil {
		t.Fatalf("Construct() error = %v", err)
	}
	m, ok := built.(*Module)
	if !ok {
		t.Fatalf("Construct() built %T, want *Module", built)
	}
	return m
}

// noderegistry registers as AutoLoad, so the loader builds it for a tenant
// with or without its table.
func TestRegisteredConstructorIsAutoLoad(t *testing.T) {
	t.Parallel()
	r, ok := modules.LookupConstruct("noderegistry")
	if !ok {
		t.Fatal("noderegistry is not registered")
	}
	if !r.AutoLoad {
		t.Fatal("noderegistry is not AutoLoad, so a tenant without its table would not load it")
	}
}

// The node lookups scope by the cluster ID the loader resolved, which reaches
// the constructor on the infra's Config.
func TestRegisteredConstructorUsesTheConfigClusterID(t *testing.T) {
	t.Parallel()
	for _, clusterID := range []string{"cluster-a", ""} {
		clusterID := clusterID
		t.Run(clusterID, func(t *testing.T) {
			t.Parallel()
			if got := constructRegistered(t, clusterID).clusterID; got != clusterID {
				t.Fatalf("module clusterID = %q, want %q", got, clusterID)
			}
		})
	}
}

// Activity dispatch rebuilds the module when the tenant's config version
// changes, so two builds must share the process's sync-run buffers for an
// atomic sync to commit what an earlier activity buffered.
func TestRegisteredConstructorSharesTheProcessSyncRunBuffers(t *testing.T) {
	t.Parallel()
	first := constructRegistered(t, "cluster-a").store.syncRunBuffers
	second := constructRegistered(t, "cluster-b").store.syncRunBuffers
	if first != processSyncRunBuffers || second != processSyncRunBuffers {
		t.Fatalf("builds got buffers %p and %p, want the process's %p", first, second, processSyncRunBuffers)
	}
}
