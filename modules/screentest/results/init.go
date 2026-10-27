// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package results

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor(ModuleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Screentest Results Module",
			Description: "Parses and stores screentest result files. A hard dependency of screentest; the table exists so screentest can declare a dependency on it and so tenants can be onboarded with it configured.",
			FieldGroups: nil,
		},
	})
}
