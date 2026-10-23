// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package command

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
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
