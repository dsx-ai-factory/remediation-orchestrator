// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mqtt

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	// Tenant creation needs the parser even though the wizard has no MQTT form.
	modules.RegisterModuleDescriptor(moduleName, modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var config ModuleConfig
			if err := json.Unmarshal(raw, &config); err != nil {
				return nil, err
			}
			return &config, nil
		},
	})
}
