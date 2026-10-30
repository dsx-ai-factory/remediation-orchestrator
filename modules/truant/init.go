// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package truant

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("truant", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		slurmMod, _, err := modules.LoadOptionalDependency[*slurm.Module](l, "slurm")
		if err != nil {
			return nil, err
		}
		if fc := cfg.FactCheckActionHandlerConfig; fc != nil && fc.Enabled && slurmMod != nil && fc.ClusterID != slurmMod.GetClusterID() {
			return nil, fmt.Errorf("truant fact_check cluster_id (%s) must match the slurm module cluster ID (%s)", fc.ClusterID, slurmMod.GetClusterID())
		}
		metricsMod, err := modules.LoadDependency[*metrics.Module](l, "metrics")
		if err != nil {
			return nil, err
		}
		// SingleTenantOnly keeps this constructor to the static loader, which
		// always sets Core.
		return NewModule(cfg, w, infra.Store, w.TaskQueue(), infra.Core.ExecuteWorkflow, slurmMod, metricsMod, infra.Config.Datacenter)
	})
}
