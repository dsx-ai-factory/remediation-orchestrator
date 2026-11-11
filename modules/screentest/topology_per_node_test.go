// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"slices"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

// fakeRegistryTopologySource stands in for the noderegistry module in pick tests.
type fakeRegistryTopologySource struct {
	provider noderegistry.TopologyProvider
}

func (f *fakeRegistryTopologySource) Topology() noderegistry.TopologyProvider {
	return f.provider
}

func TestPickTopologyProvider_PerNode(t *testing.T) {
	logger := slogt.New(t)

	enabled := &fakeRegistryTopologySource{provider: noderegistry.NewPerNodeTopologyProvider(nil)}
	provider, slurmProvider := pickTopologyProvider(logger, "test-dc", enabled, nil, nil)
	if provider == nil {
		t.Fatal("pickTopologyProvider with per_node returned nil provider")
	}
	if _, ok := provider.(*noderegistry.PerNodeTopologyProvider); !ok {
		t.Errorf("pickTopologyProvider returned %T, want *noderegistry.PerNodeTopologyProvider", provider)
	}
	if slurmProvider != nil {
		t.Errorf("pickTopologyProvider with per_node and no slurm returned non-nil SlurmProvider %T", slurmProvider)
	}

	// Slurm stays the reservation source when the registry answers topology
	// (e.g. Slinky).
	slurmMod := &slurm.Module{}
	provider, slurmProvider = pickTopologyProvider(logger, "test-dc", enabled, slurmMod, nil)
	if _, ok := provider.(*noderegistry.PerNodeTopologyProvider); !ok {
		t.Errorf("pickTopologyProvider with per_node and slurm returned %T, want *noderegistry.PerNodeTopologyProvider", provider)
	}
	if slurmProvider != SlurmProvider(slurmMod) {
		t.Errorf("pickTopologyProvider with per_node and slurm returned SlurmProvider %T, want the slurm module", slurmProvider)
	}

	// A registry without the explicit opt-in keeps the default selection; with
	// no candidate modules the pick fails loudly rather than falling back to
	// per_node.
	provider, slurmProvider = pickTopologyProvider(logger, "test-dc", &fakeRegistryTopologySource{}, nil, nil)
	if provider != nil || slurmProvider != nil {
		t.Errorf("pickTopologyProvider without opt-in = %T, %T, want nil, nil", provider, slurmProvider)
	}
}

// With per-node topology every slurm_topology block is one host, so the
// strategy is hidden from the launch form, and an explicit enable is a
// contradiction that must fail the load.
func TestDisableSlurmTopologyGrouping(t *testing.T) {
	cfg := &ModuleConfig{}
	if err := cfg.disableSlurmTopologyGrouping(); err != nil {
		t.Fatalf("disableSlurmTopologyGrouping() = %v, want nil", err)
	}
	if !slices.Contains(cfg.GroupingStrategiesDisabled, fixedPhaseTypeSlurmTopology) {
		t.Errorf("GroupingStrategiesDisabled = %v, want to include %q", cfg.GroupingStrategiesDisabled, fixedPhaseTypeSlurmTopology)
	}

	// Idempotent: a second call must not duplicate the entry.
	if err := cfg.disableSlurmTopologyGrouping(); err != nil {
		t.Fatalf("second disableSlurmTopologyGrouping() = %v, want nil", err)
	}
	if n := len(cfg.GroupingStrategiesDisabled); n != 1 {
		t.Errorf("GroupingStrategiesDisabled has %d entries, want 1", n)
	}

	enabled := &ModuleConfig{GroupingStrategiesEnabled: []string{fixedPhaseTypeSlurmTopology}}
	if err := enabled.disableSlurmTopologyGrouping(); err == nil {
		t.Error("disableSlurmTopologyGrouping() with slurm_topology enabled = nil, want error")
	}
}
