// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Per-cluster configuration: which platform backs the capabilities, and
// which Go module instance backs the cluster-manager health check. What
// describes the pipeline itself — role placements, launch identity,
// notification routing — is spec-authored; see bindings.go
package touchless

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// PlatformSlurm selects the slurm_-prefixed wrapper set
const PlatformSlurm = "slurm"

// PlatformNico selects the nico_-prefixed wrapper set
const PlatformNico = "nico"

// PlatformKubernetes selects the kubernetes_-prefixed wrapper set
const PlatformKubernetes = "kubernetes"

// PlatformDeps are the platform-neutral modules every wrapper set is built over
type PlatformDeps struct {
	ScreenTest screentestModule
	Registry   noderegistryModule
	Metrics    metricsModule
	History    historyModule
	ResolveBCM func(pipelineBindings) (BCMCapability, error)
}

// platformEntry is a platform's registration. A platform is selectable only
// through its entry, so it cannot be chosen without a parser for its
// bindings block and an assembly for its wrapper set
type platformEntry struct {
	// module names the module instance the platform's wrappers drive
	module        string
	parseBindings func(block map[string]any, specName string, bound pipelineBindings) (any, error)
	assemble      func(cfg ModuleConfig, platformMod scriptrt.Module, deps PlatformDeps) (*Module, error)
}

var platforms = map[string]platformEntry{
	PlatformSlurm: {
		module: "slurm",
		parseBindings: func(block map[string]any, specName string, bound pipelineBindings) (any, error) {
			return parseSlurmBindings(block, specName, bound)
		},
		assemble: assembleSlurm,
	},
	PlatformNico: {
		module: "nico",
		parseBindings: func(block map[string]any, specName string, bound pipelineBindings) (any, error) {
			return parseNicoBindings(block, specName, bound)
		},
		assemble: assembleNico,
	},
	PlatformKubernetes: {
		module: "kubernetes",
		parseBindings: func(block map[string]any, specName string, bound pipelineBindings) (any, error) {
			return parseKubernetesBindings(block, specName, bound)
		},
		assemble: assembleKubernetes,
	},
}

// ModuleConfig carries the touchless module's per-cluster wiring choices
type ModuleConfig struct {
	// Platform selects which wrapper set backs the capability interfaces
	// platforms own node membership, readiness and exits for this pipeline
	Platform string `toml:"platform"`

	// BCMModule names the module instance backing the cluster-manager
	// health check, when this cluster runs one. Whether a spec's check_bcm
	// asks for it is decided at spec assembly, not here — a cluster may
	// name an instance no spec currently enables
	BCMModule string `toml:"bcm_module"`
}

// defaultMaxParallelTests matches the template's launch parallelism
const defaultMaxParallelTests = 200

// Validate refuses a platform with no registry entry
func (mc ModuleConfig) Validate() error {
	if _, ok := platforms[mc.Platform]; !ok {
		return fmt.Errorf("touchless platform %q is not supported; supported: %s", mc.Platform, strings.Join(slices.Sorted(maps.Keys(platforms)), ", "))
	}
	return nil
}

// PlatformModule names the module instance a loader hands to NewPipeline
func (mc ModuleConfig) PlatformModule() (string, error) {
	if err := mc.Validate(); err != nil {
		return "", err
	}
	return platforms[mc.Platform].module, nil
}

// NewPipeline assembles the configured platform's wrapper set
func NewPipeline(cfg ModuleConfig, platformMod scriptrt.Module, deps PlatformDeps) (*Module, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return platforms[cfg.Platform].assemble(cfg, platformMod, deps)
}
