// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package builtins

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// clusterIDModule is how builtins loads slurm, the source of cluster_id(),
// without importing it.
type clusterIDModule interface {
	scriptrt.Module
	GetClusterID() string
}

func init() {
	modules.RegisterConstruct("builtins", func(_ *ModuleConfig, l *modules.Loader, _ modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		slurmMod, slurmLoaded, err := modules.LoadOptionalDependency[clusterIDModule](l, "slurm")
		if err != nil {
			return nil, err
		}
		// An absent slurm loads as a nil interface, and taking a method value
		// from it panics, so a deployment without slurm gets "" explicitly.
		clusterID := func() string { return "" }
		if slurmLoaded {
			clusterID = slurmMod.GetClusterID
		}
		return NewModule(BuiltinModuleConfig{ClusterIdGetter: clusterID}, w)
	})
}
