// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"strings"
	"testing"
)

func TestListValidatesElements(t *testing.T) {
	script := `
Inventory = typed.struct(
	names = typed.list(typed.str),
)

def check():
	inventory = Inventory(names = ["alpha", "beta"])
	if inventory.names[0] != "alpha":
		fail("wrong first list element")

check()
`

	if err := loadScript(t, "typed_list.star", script); err != nil {
		t.Fatal(err)
	}
}

func TestListRejectsInvalidContractsAndValues(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		wantErrSub string
	}{
		{
			name:       "inner is not contract",
			script:     `typed.list("str")`,
			wantErrSub: "expected typed contract, got string",
		},
		{
			name:       "unknown kwarg",
			script:     `typed.list(typed.str, default = [])`,
			wantErrSub: "got 1 keyword arguments, want none",
		},
		{
			name: "value is not list",
			script: `
Inventory = typed.struct(names = typed.list(typed.str))
Inventory(names = "alpha")
`,
			wantErrSub: "typed.struct.names: expected typed.list(typed.str), got string",
		},
		{
			name: "element has wrong type",
			script: `
Inventory = typed.struct(names = typed.list(typed.str))
Inventory(names = ["alpha", 42])
`,
			wantErrSub: "typed.struct.names[1]: expected typed.str, got int",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := loadScript(t, tt.name+".star", tt.script)
			if err == nil {
				t.Fatal("LoadScript succeeded, want error")
			}
			if !strings.Contains(err.Error(), tt.wantErrSub) {
				t.Fatalf("LoadScript error = %q, want substring %q", err, tt.wantErrSub)
			}
		})
	}
}
