// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico_test

import (
	"slices"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
)

func TestRedactionConfiguration(t *testing.T) {
	for _, tt := range []struct {
		name, config     string
		defaults, custom bool
	}{
		{"omitted", "", true, false},
		{"empty section", "[modules.nico.redaction]", true, false},
		{"replacement", `[modules.nico.redaction]
fields = ["Machine.serial_number"]`, false, true},
		{"disabled", `[modules.nico.redaction]
fields = []`, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := moduleloader.NewConfigFromTOML("[modules.nico]\n" + tt.config)
			if err != nil {
				t.Fatal(err)
			}
			var cfg nico.ModuleConfig
			if err = parsed.GetModuleConfig("nico", &cfg); err != nil {
				t.Fatal(err)
			}
			fields := cfg.Redaction.Fields
			if (fields == nil) != tt.defaults || slices.Contains(fields, "Machine.serial_number") != tt.custom {
				t.Errorf("unexpected decoded fields: %#v", fields)
			}
		})
	}
}
