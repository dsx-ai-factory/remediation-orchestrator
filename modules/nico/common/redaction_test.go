// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package common

import "testing"

func TestResponseRedaction(t *testing.T) {
	r, err := NewRedactor([]string{"forge.ExpectedMachine.assetID", "ExpectedMachine.serialNumber", "*_token", "customKey", "*_password", "api_key", "v2_key"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		owner, field string
		want         bool
	}{
		{"", "BMCPassword", true},
		{"", "defaultBmcPassword", true},
		{"", "BMC_PASSWORD", true},
		{"", "bmc-password", true},
		{"", "APIKey", true},
		{"", "v2Key", true},
		{"", "v_2_key", false},
		{"", "v2key", false},
		{"", "api.key", false},
		{"", "api key", false},
		{"", " api_key ", false},
		{"", "rack/bmc_password", true},
		{"", "rack/password", false},
		{"", "password", false},
		{"", "bmc_password_policy", false},
		{"", "passwordEnabled", false},
		{"", "passwordPolicy", false},
		{"", "authToken", true},
		{"", "token", false},
		{"", "custom-key", true},
		{"forge.ExpectedMachine", "asset_id", true},
		{"ExpectedMachine", "assetID", false},
		{"forge_ExpectedMachine", "assetID", false},
		{"forge.ExpectedMachine", "asset.ID", false},
		{"other.ExpectedMachine", "assetID", false},
		{"ExpectedMachine", "serial_number", true},
		{"forge.ExpectedMachine", "serialNumber", true},
		{"Machine", "serialNumber", false},
	} {
		if got := r.Matches(tt.owner, tt.field); got != tt.want {
			t.Errorf("%s.%s: matched %t, want %t", tt.owner, tt.field, got, tt.want)
		}
	}
	for _, field := range []string{"", "*", "*.key", "x..key", " *_key", "name*", "a?b", "[ab]", "*_a.b", "Machine.*_key", "*_", "a/b"} {
		if _, err := NewRedactor([]string{field}); err == nil {
			t.Errorf("accepted invalid field %q", field)
		}
	}
}

func TestRedactorWithoutFields(t *testing.T) {
	for _, fields := range [][]string{nil, {}} {
		r, err := NewRedactor(fields)
		if err != nil {
			t.Fatal(err)
		}
		if r.Enabled() || r.Matches("forge.ExpectedMachine", "bmc_password") {
			t.Errorf("unexpected redaction for %#v", fields)
		}
	}
}
