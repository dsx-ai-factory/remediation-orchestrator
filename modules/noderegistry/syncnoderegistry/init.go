// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package syncnoderegistry

import (
	"encoding/json"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func init() {
	modules.RegisterModuleDescriptor("syncnoderegistry", modules.ModuleRegistration{
		ParseConfig: func(raw json.RawMessage) (modules.ModuleConfig, error) {
			var c ModuleConfig
			if err := json.Unmarshal(raw, &c); err != nil {
				return nil, err
			}
			return &c, nil
		},
		ConfigDescriptor: &modules.ModuleConfigDescriptor{
			DisplayName: "Sync Node Registry Module",
			Description: "Periodically syncs the node registry from a populator (e.g. a Starlark script)",
			FieldGroups: []modules.FormFieldGroup{
				{
					Rows: []modules.FormRow{
						{Fields: []modules.FormField{
							{
								ID:          "syncnoderegistry-sync-interval",
								JSONPath:    "sync_interval",
								Label:       "Sync Interval",
								Type:        "duration",
								Placeholder: "e.g. 300s, 5m, 1h",
								HelpText:    "How often to run the populator and sync the node registry",
								Required:    true,
							},
							{
								ID:          "syncnoderegistry-populator",
								JSONPath:    "populator",
								Label:       "Populator",
								Type:        "text",
								Placeholder: "script",
								HelpText:    "Source used to populate node registry rows; 'script' or 'kubernetes' are supported",
								Required:    true,
							},
						}},
						{Fields: []modules.FormField{
							{
								ID:          "syncnoderegistry-hostname-tag-patterns",
								JSONPath:    "hostname_tag_patterns",
								Label:       "Hostname Tag Patterns",
								Type:        "key_value_map",
								Placeholder: "scontrol-host = .*-login.*",
								HelpText:    "One `tag = hostname_regex` pair per line; nodes whose hostname matches the regex get the tag",
							},
						}},
					},
				},
			},
		},
	})
}
