// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"strings"
	"testing"
)

func TestPrimitiveContractsLoad(t *testing.T) {
	script := `
def check():
	if str(typed.str) != "typed.str":
		fail("unexpected typed.str string")
	if str(typed.int) != "typed.int":
		fail("unexpected typed.int string")
	if str(typed.bool) != "typed.bool":
		fail("unexpected typed.bool string")
	if str(typed.float) != "typed.float":
		fail("unexpected typed.float string")
	if str(typed.any) != "typed.any":
		fail("unexpected typed.any string")

check()
`

	if err := loadScript(t, "typed_primitives.star", script); err != nil {
		t.Fatal(err)
	}
}

func TestModuleMembersExact(t *testing.T) {
	want := map[string]bool{
		"any":      true,
		"bool":     true,
		"dict":     true,
		"float":    true,
		"int":      true,
		"list":     true,
		"optional": true,
		"str":      true,
		"struct":   true,
	}
	if len(Module.Members) != len(want) {
		t.Fatalf("Module.Members has %d members, want %d: %v", len(Module.Members), len(want), Module.Members)
	}
	for name := range want {
		if _, ok := Module.Members[name]; !ok {
			t.Errorf("Module.Members missing %q", name)
		}
	}
}

func TestPrimitiveUnknownAttrFails(t *testing.T) {
	for _, attr := range []string{"string", "none", "fn", "bind", "Result"} {
		t.Run(attr, func(t *testing.T) {
			err := loadScript(t, "typed_missing.star", `typed.`+attr)
			if err == nil {
				t.Fatal("LoadScript succeeded, want missing typed attribute error")
			}
			if !strings.Contains(err.Error(), "has no ."+attr) {
				t.Fatalf("LoadScript error = %q, want missing typed.%s error", err, attr)
			}
		})
	}
}
