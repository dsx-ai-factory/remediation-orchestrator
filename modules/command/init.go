// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"encoding/json"
	"fmt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// executorModule is how command loads ssh, its one executor: ssh imports
// command, so this package cannot name *ssh.Module.
type executorModule interface {
	scriptrt.Module
	CommandExecutor
}

func init() {
	modules.RegisterConstruct("command", func(cfg *ModuleConfig, l *modules.Loader, _ modules.Infra, _ worker.Worker) (scriptrt.Module, error) {
		executors := map[string]CommandExecutor{}
		sshMod, ok, err := modules.LoadOptionalDependency[executorModule](l, "ssh")
		if err != nil {
			return nil, err
		}
		if ok {
			executors["ssh"] = sshMod
		}
		if len(executors) == 0 {
			return nil, fmt.Errorf("no command executors available, at least one must be loaded")
		}
		// Hard: featureflags is always loaded and command calls it unguarded.
		ffMod, err := modules.LoadDependency[*featureflags.Module](l, "featureflags")
		if err != nil {
			return nil, err
		}
		return NewModule(cfg, executors, ffMod)
	})
	modules.RegisterModuleDescriptor("command", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Command Module",
			Description: "Settings for executing shell commands on remote nodes",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "command-default-timeout",
								JSONPath:    "default_timeout",
								Label:       "Default Timeout",
								Type:        "duration",
								Placeholder: "e.g. 30s",
								HelpText:    "Default timeout for a single command (Go duration, must be >= 1s)",
								Required:    true,
							},
							{
								ID:          "command-execution-method",
								JSONPath:    "execution_method",
								Label:       "Execution Method",
								Type:        "text",
								Placeholder: "ssh",
								HelpText:    "Transport used to run commands; only 'ssh' is supported",
								Required:    true,
							},
						}},
					},
				},
			},
		},
	})
}
