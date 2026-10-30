// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scripttesting

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	// read_file, read_file_content and create_large_file dispatch bare,
	// multi-argument activities the dynamic router can neither route (no
	// module prefix) nor invoke (not a single struct argument). Without Core
	// the constructor passes no worker, which drops both the registrations and
	// the bindings, so a call to one fails as an undefined attribute when it
	// runs instead of dispatching to an activity nobody serves. With Core they
	// register on the process worker, which serves them. The file sources and
	// create_file need no activity and work either way.
	modules.RegisterConstruct("testing", func(cfg *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		var activityWorker worker.Worker
		if infra.Core != nil {
			activityWorker = w
		}
		return scriptrt.NewTestingModuleWithConfig(activityWorker, cfg), nil
	})
}
