// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domains

import (
	"context"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/kubernetes"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	topo "github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// slurmDomainsTopologyAdapter satisfies TopologyProvider with the slurm
// module, which resolves the deployment cluster ID internally. The clusterID
// parameter stays on the interface because the kubernetes implementation needs
// it as a per-call kubeconfig context selector.
// TODO: delete this adapter once the kubernetes side of the interface settles
type slurmDomainsTopologyAdapter struct {
	sm *slurm.Module
}

func (a slurmDomainsTopologyAdapter) GetHostnamesInDomain(ctx context.Context, _, hostname string) ([]string, error) {
	return a.sm.GetHostnamesInDomain(ctx, hostname)
}

func (a slurmDomainsTopologyAdapter) GetTopologyHierarchyCtx(ctx context.Context) (*topo.Hierarchy, error) {
	return a.sm.GetTopologyHierarchyCtx(ctx)
}

func init() {
	// Skipped when neither slurm nor kubernetes is loaded: NewModule returns
	// no module without a topology source, and binding that nil would panic
	// on the first call. A configured provider is a hard dependency, so a
	// broken one fails domains instead of quietly dropping the topology.
	modules.RegisterConstruct("domains", func(_ *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		var topology TopologyProvider
		var clusterIDFn func() string
		slurmMod, slurmLoaded, err := modules.LoadIfConfigured[*slurm.Module](l, "slurm")
		if err != nil {
			return nil, err
		}
		k8sMod, k8sLoaded, err := modules.LoadIfConfigured[*kubernetes.Module](l, kubernetes.ModuleName)
		if err != nil {
			return nil, err
		}
		switch {
		case slurmLoaded:
			topology = slurmDomainsTopologyAdapter{sm: slurmMod}
			clusterIDFn = slurmMod.GetClusterID
		case k8sLoaded:
			topology = k8sMod.GetActivities()
		default:
			return nil, fmt.Errorf("%w: domains requires slurm or kubernetes", modules.ErrDependencyNotConfigured)
		}
		return NewModule(topology, clusterIDFn, w, infra.Maestro(w).JoinCoordinator, infra.Pool)
	})
}
