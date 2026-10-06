// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package syncnoderegistry

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nautobot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/scriptnoderegistrypopulator"
)

func TestCollectorByNameScriptRequiresModule(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorScript,
	}
	_, err := collectorByName(cfg.Populator, nil, nil, nil)
	if err == nil {
		t.Fatal("expected error when script module is not loaded")
	}
}

func TestCollectorByNameKubernetesRequiresModule(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorKubernetes,
	}
	_, err := collectorByName(cfg.Populator, nil, nil, nil)
	if err == nil {
		t.Fatal("expected error when kubernetes module is not loaded")
	}
}

func TestCollectorByNameNautobotRequiresModule(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorNautobot,
	}
	_, err := collectorByName(cfg.Populator, nil, nil, nil)
	if err == nil {
		t.Fatal("expected error when nautobot module is not loaded")
	}
}

func TestCollectorByNameNautobotRequiresRegistryConfig(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorNautobot,
	}
	_, err := collectorByName(cfg.Populator, nil, nil, &nautobot.Module{})
	if err == nil {
		t.Fatal("expected error when nautobot module has no registry configuration")
	}
}

func TestCollectorByNameScript(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorScript,
	}
	collector, err := collectorByName(cfg.Populator, &scriptnoderegistrypopulator.Module{}, nil, nil)
	if err != nil {
		t.Fatalf("collectorByName() error = %v", err)
	}
	if _, ok := collector.(*scriptCollector); !ok {
		t.Fatalf("collector type = %T, want *scriptCollector", collector)
	}
}

func TestCollectorByNameKubernetes(t *testing.T) {
	t.Parallel()

	cfg := &ModuleConfig{
		SyncInterval: "5m",
		Populator:    PopulatorKubernetes,
	}
	collector, err := collectorByName(cfg.Populator, nil, &kubernetes.Module{}, nil)
	if err != nil {
		t.Fatalf("collectorByName() error = %v", err)
	}
	if _, ok := collector.(*kubernetesCollector); !ok {
		t.Fatalf("collector type = %T, want *kubernetesCollector", collector)
	}
}

func TestCollectorByNameUnsupported(t *testing.T) {
	t.Parallel()

	_, err := collectorByName("shoreline", nil, nil, nil)
	if err == nil {
		t.Fatal("expected error for unsupported populator")
	}
}
