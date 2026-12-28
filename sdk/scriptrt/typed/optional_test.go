// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"strings"
	"testing"
)

func TestOptionalAllowsMissingAndNoneFields(t *testing.T) {
	script := `
Person = typed.struct(
	name = typed.str,
	nickname = typed.optional(typed.str),
	state = typed.optional(typed.str, default = "new"),
)

def check():
	p = Person(name = "Ada")
	if p.nickname != None:
		fail("missing optional field should default to None")
	if p.state != "new":
		fail("missing optional field should use explicit default")

	q = Person(name = "Grace", nickname = None, state = "active")
	if q.nickname != None:
		fail("explicit None should be allowed")
	if q.state != "active":
		fail("explicit optional value should be used")

check()
`

	if err := loadScript(t, "typed_optional.star", script); err != nil {
		t.Fatal(err)
	}
}

func TestOptionalRejectsInvalidContractsAndDefaults(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		wantErrSub string
	}{
		{
			name:       "inner is not contract",
			script:     `typed.optional("str")`,
			wantErrSub: "expected typed contract, got string",
		},
		{
			name:       "unknown kwarg",
			script:     `typed.optional(typed.str, fallback = "x")`,
			wantErrSub: `unknown keyword argument "fallback"`,
		},
		{
			name:       "default has wrong type",
			script:     `typed.optional(typed.str, default = 42)`,
			wantErrSub: "typed.optional default: expected typed.str, got int",
		},
		{
			name: "value has wrong type",
			script: `
Person = typed.struct(nickname = typed.optional(typed.str))
Person(nickname = 42)
`,
			wantErrSub: "typed.struct.nickname: expected typed.str, got int",
		},
		{
			name: "mutable default is frozen",
			script: `
Inventory = typed.struct(tags = typed.optional(typed.list(typed.str), default = []))
inventory = Inventory()
inventory.tags.append("rack")
`,
			wantErrSub: "frozen",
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
