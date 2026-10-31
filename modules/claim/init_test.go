// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package claim

import (
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Durable claims need a pool only in a build that runs activities. A
// metadata-only build turns them off on its own copy of the config.
func TestRegisteredConstructorNeedsAPoolOnlyToRunActivities(t *testing.T) {
	t.Parallel()
	r, ok := modules.LookupConstruct(ModuleName)
	if !ok {
		t.Fatal("claim is not registered")
	}
	for _, tc := range []struct {
		name         string
		metadataOnly bool
		wantErr      string
	}{
		{name: "metadata-only build", metadataOnly: true},
		{name: "running build", wantErr: "durable claims require a database pool"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := &ModuleConfig{EnableDurableClaims: true}
			infra := modules.NoopInfra()
			infra.MetadataOnly = tc.metadataOnly
			built, err := r.Construct(cfg, nil, infra, worker.NewMockWorker())
			if !cfg.EnableDurableClaims {
				t.Error("Construct changed the caller's config")
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Construct() error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Construct() error = %v", err)
			}
			if m, ok := built.(*Module); !ok || m.config.EnableDurableClaims {
				t.Errorf("Construct() built %#v, want a *Module with durable claims off", built)
			}
		})
	}
}
