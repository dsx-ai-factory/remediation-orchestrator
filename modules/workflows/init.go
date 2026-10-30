// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workflows

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// ModuleConfig is empty: the module has no settings. It exists so the module
// can register a constructor, and so the loaders can read how it loads.
type ModuleConfig struct{}

func (ModuleConfig) Validate() error { return nil }

// AutoLoad and Builtin put register_workflow at the top level on every tenant
// and in the runtime that compiles scripts before any tenant is known.
func (ModuleConfig) AutoLoad() bool { return true }
func (ModuleConfig) Builtin() bool  { return true }

func init() {
	modules.RegisterConstruct("workflows", func(_ *ModuleConfig, _ *modules.Loader, infra modules.Infra, _ worker.Worker) (scriptrt.Module, error) {
		return NewModule(infra.Store), nil
	})
}
