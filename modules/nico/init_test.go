// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

// callHomeConfig has one data hall reached through Agent call-home, the shape
// that needs a router.
func callHomeConfig() *ModuleConfig {
	return &ModuleConfig{DataHalls: []DataHallConfig{{
		Cluster:       "data-hall-one",
		SiteID:        "site-one",
		AgentCallHome: true,
	}}}
}

func TestConstructPicksTheCallHomeRouter(t *testing.T) {
	t.Parallel()
	router := &recordingCallHomeDispatcher{}
	for _, tc := range []struct {
		name         string
		metadataOnly bool
		router       CallHomeDispatcher
		want         CallHomeDispatcher
		wantErr      string
	}{
		{name: "metadata-only build without a router gets bindings only", metadataOnly: true, want: unavailableCallHomeDispatcher{}},
		{name: "running build without a router fails", wantErr: "nico module: Agent call-home dispatcher is required"},
		{name: "running build uses the router", router: router, want: router},
		{name: "metadata-only build uses the router when there is one", metadataOnly: true, router: router, want: router},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			infra := modules.NoopInfra()
			infra.MetadataOnly = tc.metadataOnly
			m, err := construct(callHomeConfig(), infra, workertest.NewRecordingWorker(), tc.router)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("construct() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("construct() error = %v", err)
			}
			t.Cleanup(func() {
				if closeErr := m.Close(); closeErr != nil {
					t.Errorf("Close() error = %v", closeErr)
				}
			})
			if got := m.activities.callHomeDispatcher; got != tc.want {
				t.Errorf("call-home router = %#v, want %#v", got, tc.want)
			}
			if m.tenantWorkflowExecutor != infra.TenantWorkflowExecutor {
				t.Error("construct dropped the infra's tenant workflow executor")
			}
		})
	}
}

// The registered constructor reads the process router. The test swaps that
// router, so it does not run in parallel with the rest of the package.
func TestRegisteredConstructorUsesTheProcessRouter(t *testing.T) {
	r, ok := modules.LookupConstruct("nico")
	if !ok {
		t.Fatal("nico is not registered")
	}
	previous := installedCallHomeDispatcher()
	t.Cleanup(func() { SetCallHomeDispatcher(previous) })

	SetCallHomeDispatcher(nil)
	if _, err := r.Construct(callHomeConfig(), nil, modules.NoopInfra(), workertest.NewRecordingWorker()); err == nil || !strings.Contains(err.Error(), "Agent call-home dispatcher is required") {
		t.Fatalf("no router set: Construct() error = %v, want the dispatcher-required error", err)
	}

	router := &recordingCallHomeDispatcher{}
	SetCallHomeDispatcher(router)
	built, err := r.Construct(callHomeConfig(), nil, modules.NoopInfra(), workertest.NewRecordingWorker())
	if err != nil {
		t.Fatalf("router set: Construct() error = %v", err)
	}
	m, ok := built.(*Module)
	if !ok {
		t.Fatalf("Construct() built %T, want *Module", built)
	}
	t.Cleanup(func() {
		if closeErr := m.Close(); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	})
	if got := m.activities.callHomeDispatcher; got != CallHomeDispatcher(router) {
		t.Errorf("call-home router = %#v, want the one SetCallHomeDispatcher installed", got)
	}
}
