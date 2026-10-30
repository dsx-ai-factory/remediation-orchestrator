// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jsmassets

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterFamily("jsmassets_", func(cfg *ModuleConfig, name string, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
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
		jsma, err := cfg.JiraAssetsClient()
		if err != nil {
			return nil, err
		}
		return New(cfg, name, w, jsma), nil
	})
}
