// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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

// AutoLoad and Builtin together say: present on every tenant, with
// register_workflow at the top level of the script rather than under a name.
func (ModuleConfig) AutoLoad() bool { return true }
func (ModuleConfig) Builtin() bool  { return true }

func init() {
	modules.RegisterConstruct("workflows", func(_ *ModuleConfig, _ *modules.Loader, infra modules.Infra, _ worker.Worker) (scriptrt.Module, error) {
		return NewModule(infra.Store), nil
	})
}
