// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("runbooks", func(cfg *ModuleConfig, l *modules.Loader, infra modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		commandMod, err := modules.LoadDependency[*command.Module](l, "command")
		if err != nil {
			return nil, err
		}
		nrMod, err := modules.LoadDependency[*noderegistry.Module](l, "noderegistry")
		if err != nil {
			return nil, err
		}
		featureFlagsMod, err := modules.LoadDependency[*featureflags.Module](l, "featureflags")
		if err != nil {
			return nil, err
		}
		objectstoreMod, _, err := modules.LoadOptionalDependency[*objectstore.Module](l, "objectstore")
		if err != nil {
			return nil, err
		}
		filetransferMod, _, err := modules.LoadOptionalDependency[*filetransfer.Module](l, filetransfer.ModuleName)
		if err != nil {
			return nil, err
		}
		sshMod, _, err := modules.LoadOptionalDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		enrootMod, _, err := modules.LoadOptionalDependency[*enroot.Module](l, enroot.ModuleName)
		if err != nil {
			return nil, err
		}
		return NewModule(cfg, commandMod, nrMod, featureFlagsMod, objectstoreMod, filetransferMod, sshMod, enrootMod, infra.Config.Datacenter, w)
	})
}
