// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
)

// NewSimPipeline assembles the module over a simulator-backed SlurmAPI, so a
// simulated run shares every wrapper above that seam with production; bcmHealth
// arrives resolved so a harness can observe or refuse the manager check
func NewSimPipeline(cfg ModuleConfig, sim SlurmAPI, screentestMod screentestModule,
	registryMod noderegistryModule, metrics MetricsCapability, historyMod historyModule, bcmHealth BCMCapability,
) (*Module, error) {
	if sim == nil {
		return nil, fmt.Errorf("touchless sim assembly got no platform simulator")
	}
	if bcmHealth == nil {
		return nil, fmt.Errorf("touchless sim assembly got no BCM capability; wire NewBCMHealth or AllClearBCM")
	}
	resolveBCM := func(pipelineBindings) (BCMCapability, error) {
		return bcmHealth, nil
	}
	return assembleSlurmWrappedPipeline(cfg, sim, screentestMod, registryMod, metrics, historyMod, resolveBCM)
}
