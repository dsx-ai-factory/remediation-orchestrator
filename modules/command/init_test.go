// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package command

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func TestCommandModuleConfigDescriptorExecutionMethod(t *testing.T) {
	desc, ok := modules.GetModuleConfigDescriptor("command")
	if !ok {
		t.Fatal("command module not registered with a ConfigDescriptor")
	}

	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				if field.JSONPath != "execution_method" {
					continue
				}
				if !field.Required {
					t.Error("execution_method field is not required")
				}
				if field.Placeholder != "ssh" {
					t.Errorf("execution_method placeholder = %q, want %q", field.Placeholder, "ssh")
				}
				if field.HelpText != "Transport used to run commands; only 'ssh' is supported" {
					t.Errorf("execution_method help text = %q, want %q", field.HelpText, "Transport used to run commands; only 'ssh' is supported")
				}
				return
			}
		}
	}

	t.Error("ConfigDescriptor missing execution_method field")
}
