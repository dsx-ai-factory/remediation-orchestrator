// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jirasm

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterFamily("jirasm_", func(cfg *ModuleConfig, name string, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		// moduleRegistry holds each instance process-wide, keyed by module
		// name, to reattach clients to objects that crossed an activity
		// boundary. Built per tenant, a second tenant with the same table name
		// would replace the first one's entry, and the per-activity rebuilds
		// would write the map concurrently.
		// TODO: build it per tenant once that map is keyed by tenant and config
		// instance and safe for concurrent use.
		if err := infra.RequireCore(name); err != nil {
			return nil, err
		}
		sm, sw, err := cfg.JiraClients()
		if err != nil {
			return nil, err
		}
		signalstoreMod, err := modules.LoadDependency[*signalstore.Module](l, signalstore.ModuleName)
		if err != nil {
			return nil, err
		}
		m := infra.Maestro(w)
		return New(cfg, name, infra.Store, w, sm, sw, signalstoreMod, infra.Config.Datacenter, m.GetEntrypoints, m.ExecuteWorkflowFromWorkflow)
	})
}
