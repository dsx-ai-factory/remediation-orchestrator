// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package childworkflows

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	// Under the dynamic loader the worker has no task queue, and an empty child
	// queue inherits the parent's, so children land on the tenant's worker.
	modules.RegisterConstruct("childworkflow", func(_ *ModuleConfig, _ *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		return New(infra.Maestro(w), w.TaskQueue()), nil
	})
}
