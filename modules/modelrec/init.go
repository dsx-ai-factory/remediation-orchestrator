// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package modelrec

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("modelrec", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		llmMod, err := modules.LoadDependency[*llm.Module](l, cfg.LLMModuleName)
		if err != nil {
			return nil, err
		}
		objectstoreMod, err := modules.LoadDependency[*objectstore.Module](l, "objectstore")
		if err != nil {
			return nil, err
		}
		return NewModule(cfg, llmMod, objectstoreMod, infra.Pool, w)
	})
}
