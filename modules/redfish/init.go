// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package redfish

import (
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func init() {
	modules.RegisterConstruct("redfish", func(cfg *ModuleConfig, l *modules.Loader, _ modules.Infra, w worker.Worker) (scriptrt.Module, error) {
		// ssh only tunnels the Redfish queries; without a tunnel_host they go
		// straight to the BMC. A tunnel_host without ssh, or a missing
		// REDFISH_PASSWORD, reads as not configured, so the tenant's other
		// modules still load.
		sshMod, _, err := modules.LoadOptionalDependency[*ssh.Module](l, "ssh")
		if err != nil {
			return nil, err
		}
		if cfg.TunnelHost != "" && sshMod == nil {
			return nil, fmt.Errorf("redfish tunnel_host requires ssh: %w", modules.ErrDependencyNotConfigured)
		}
		if cfg.Secrets["REDFISH_PASSWORD"] == "" {
			return nil, fmt.Errorf("redfish requires REDFISH_PASSWORD: %w", modules.ErrDependencyNotConfigured)
		}
		// A nil credential provider makes NewModule use the REDFISH_PASSWORD
		// secret for every BMC.
		return NewModule(cfg, w, sshMod, nil)
	})
}
