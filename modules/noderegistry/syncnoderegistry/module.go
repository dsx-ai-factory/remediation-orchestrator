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
	"fmt"
	"regexp"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nautobot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry/scriptnoderegistrypopulator"
)

func collectorByName(
	name string,
	scriptModule *scriptnoderegistrypopulator.Module,
	k8sModule *kubernetes.Module,
	nautobotModule *nautobot.Module,
) (NodeInventoryCollector, error) {
	switch name {
	case PopulatorScript:
		return newScriptCollector(scriptModule)
	case PopulatorKubernetes:
		return newKubernetesCollector(k8sModule)
	case PopulatorNautobot:
		return newNautobotCollector(nautobotModule)
	default:
		return nil, fmt.Errorf("unsupported populator %q", name)
	}
}

func NewModule(
	cfg *ModuleConfig,
	w worker.Worker,
	noderegistryModule *noderegistry.Module,
	scriptModule *scriptnoderegistrypopulator.Module,
	k8sModule *kubernetes.Module,
	nautobotModule *nautobot.Module,
	metricsModule *metrics.Module,
) (*Module, error) {
	if noderegistryModule == nil {
		return nil, fmt.Errorf("noderegistry module is required")
	}
	if metricsModule == nil {
		return nil, fmt.Errorf("metrics module is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	collector, err := collectorByName(cfg.Populator, scriptModule, k8sModule, nautobotModule)
	if err != nil {
		return nil, err
	}

	compiledHostnameTagMappings := make(map[string]*regexp.Regexp)
	for tagName, pattern := range cfg.HostnameTagPatterns {
		regex, compileErr := regexp.Compile(pattern)
		if compileErr != nil {
			return nil, fmt.Errorf("failed to compile hostname regex pattern '%s' for tag '%s': %w", pattern, tagName, compileErr)
		}
		compiledHostnameTagMappings[tagName] = regex
	}

	nm := &Module{
		metrics:                     metricsModule,
		cfg:                         cfg,
		noderegistry:                noderegistryModule,
		collector:                   collector,
		populatorName:               cfg.Populator,
		scriptModule:                scriptModule,
		k8sModule:                   k8sModule,
		nautobotModule:              nautobotModule,
		compiledHostnameTagMappings: compiledHostnameTagMappings,
	}

	if err := nm.defineMetrics(); err != nil {
		return nil, fmt.Errorf("failed to define metrics: %w", err)
	}

	w.RegisterWorkflow(noderegistry.PopulateNodeRegistryWorkflowType, nm.populateNodeRegistry)

	return nm, nil
}
