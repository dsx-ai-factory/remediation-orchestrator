// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package recidivism

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// topologyModule loads slurm as the TopologyProvider recidivism uses, without
// importing slurm. An unconfigured slurm comes back as a nil interface, which
// NewModule reads as no provider.
type topologyModule interface {
	scriptrt.Module
	TopologyProvider
}

func init() {
	modules.RegisterConstruct("recidivism", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		historyMod, err := modules.LoadDependency[*history.Module](l, "history")
		if err != nil {
			return nil, err
		}
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		slurmMod, _, err := modules.LoadOptionalDependency[topologyModule](l, "slurm")
		if err != nil {
			return nil, err
		}
		return NewModule(cfg, historyMod, nrMod, slurmMod, infra.Config.Datacenter, w, infra.Logger)
	})
}
