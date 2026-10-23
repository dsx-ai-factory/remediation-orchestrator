// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package featureflags

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor("featureflags", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Feature Flags Module",
			Description: "Feature flag toggles for runtime behavior",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:       "featureflags-use-ambient-featureflags",
								JSONPath: "use_ambient_featureflags",
								Label:    "Use Ambient Feature Flags",
								Type:     "checkbox",
								HelpText: "Read feature flags from the ambient workflow context instead of querying the store",
							},
						}},
					},
				},
			},
		},
	})
}
