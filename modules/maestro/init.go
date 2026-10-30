// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package maestro

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("maestro", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		signalstoreMod, err := modules.LoadDependency[*signalstore.Module](l, signalstore.ModuleName)
		if err != nil {
			return nil, err
		}
		// SingleTenantOnly keeps this constructor to the static loader, which
		// always sets Core.
		return NewModule(cfg, infra.Store, w, signalstoreMod, infra.Core)
	})
}
