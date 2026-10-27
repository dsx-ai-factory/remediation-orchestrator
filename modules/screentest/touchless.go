// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// TouchlessSeam pins every policy knob the touchless seam hides, exported so
// simulator-backed assemblies reuse the pins instead of restating them
type TouchlessSeam struct {
	*Module
}

// ResolveScreenTest hands the engine the module's validator as an opaque
// handle, which only LaunchScreenTest below opens
func (s TouchlessSeam) ResolveScreenTest(ctx workflow.Context, scriptName, workflowName string) (touchless.ResolvedScreenTest, error) {
	validator, err := s.Module.ResolveScreenTest(ctx, scriptName, workflowName)
	if err != nil {
		return touchless.ResolvedScreenTest{}, err
	}
	return touchless.NewResolvedScreenTest(validator, validator.DeclaredLaunchArgNames()), nil
}

// LaunchScreenTest applies the seam's launch pins over the module's gated launch
func (s TouchlessSeam) LaunchScreenTest(ctx workflow.Context, test touchless.ResolvedScreenTest, hostnames, tags []string, maxParallelTests int, launchArgsFor pipeline.LaunchArgsFor, minLaunchable int) (bool, string, []string, error) {
	validator, ok := test.Handle().(*Validator)
	if !ok {
		return false, "", nil, fmt.Errorf("launch carries a %T, not a resolved validator; refusing a producer bug", test.Handle())
	}
	// the pins, named so the call site states its meaning
	var noSieve *SieveConfig          // the pipeline's own gates decide cohorts
	const standardWorkflowNaming = "" // runs take the module's standard workflow ids
	const launchAsync = true          // a tick dispatches and exits; completion is read from recorded state
	return s.Module.LaunchScreenTest(ctx, validator, hostnames, tags, maxParallelTests, launchArgsFor, noSieve, standardWorkflowNaming, minLaunchable, launchAsync)
}

func (s TouchlessSeam) GetOrCreatePipelineRun(ctx workflow.Context, scope pipeline.PipelineScope) (int64, error) {
	return s.Module.GetOrCreatePipelineRun(ctx, scope)
}

// touchless registers here because it reaches screentest only through this
// seam, which keeps the touchless package free of the screentest module.
func init() {
	modules.RegisterConstruct("touchless", func(cfg *touchless.ModuleConfig, l *modules.Loader, _ modules.Infra, _ worker.Worker) (scriptrt.Module, error) {
		platformName, err := cfg.PlatformModule()
		if err != nil {
			return nil, err
		}
		platformMod, err := modules.LoadDependency[scriptrt.Module](l, platformName)
		if err != nil {
			return nil, err
		}
		screentestMod, err := modules.LoadDependency[*Module](l, ModuleName)
		if err != nil {
			return nil, err
		}
		registryMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		seam := TouchlessSeam{screentestMod}
		// whether any resolved spec's check_bcm can be honored is a per-spec
		// question the module answers at each tick; this cluster's own
		// question is only whether it names an instance at all
		var bcmMod *bcm.Module
		if cfg.BCMModule != "" {
			if bcmMod, err = modules.LoadDependency[*bcm.Module](l, cfg.BCMModule); err != nil {
				return nil, fmt.Errorf("touchless bcm_module %q is unavailable: %w", cfg.BCMModule, err)
			}
		}
		return touchless.NewPipeline(*cfg, platformMod, touchless.PlatformDeps{
			ScreenTest: seam,
			Registry:   registryMod,
			Metrics:    metricsMod,
			History:    historyMod,
			ResolveBCM: touchless.NewBCMResolver(bcmMod),
		})
	})
}
