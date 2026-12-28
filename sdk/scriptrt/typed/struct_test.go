// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"strings"
	"testing"
)

func TestStructConstructsAndValidatesFields(t *testing.T) {
	script := `
Address = typed.struct(
	city = typed.str,
)

Person = typed.struct(
	name = typed.str,
	age = typed.int,
	address = Address,
)

def check():
	p = Person(name = "Ada", age = 42, address = Address(city = "London"))
	if p.name != "Ada":
		fail("wrong name")
	if p.age != 42:
		fail("wrong age")
	if p.address.city != "London":
		fail("wrong city")

check()
`

	if err := loadScript(t, "typed_struct.star", script); err != nil {
		t.Fatal(err)
	}
}

func TestStructRejectsInvalidDeclarationsAndValues(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		wantErrSub string
	}{
		{
			name:       "positional argument",
			script:     `typed.struct("Person", name = typed.str)`,
			wantErrSub: "got 1 positional arguments, want keyword fields",
		},
		{
			name:       "field is not contract",
			script:     `typed.struct(name = "str")`,
			wantErrSub: `field "name" must be a typed contract`,
		},
		{
			name: "missing required field",
			script: `
Person = typed.struct(name = typed.str, age = typed.int)
Person(name = "Ada")
`,
			wantErrSub: "missing required fields: age",
		},
		{
			name: "unknown field",
			script: `
Person = typed.struct(name = typed.str)
Person(name = "Ada", age = 42)
`,
			wantErrSub: `unknown field "age"`,
		},
		{
			name: "wrong field type",
			script: `
Person = typed.struct(name = typed.str)
Person(name = 42)
`,
			wantErrSub: "typed.struct.name: expected typed.str, got int",
		},
		{
			name: "nested plain struct",
			script: `
Person = typed.struct(name = typed.str)
Wrapper = typed.struct(person = Person)
Wrapper(person = struct(name = "Ada"))
`,
			wantErrSub: "typed.struct.person: expected typed.struct, got struct",
		},
		{
			name: "nested different typed struct contract",
			script: `
Person = typed.struct(name = typed.str)
OtherPerson = typed.struct(name = typed.str)
Wrapper = typed.struct(person = Person)
Wrapper(person = OtherPerson(name = "Ada"))
`,
			wantErrSub: "typed.struct.person: expected matching typed.struct contract",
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

func TestStructValuesAreUnhashable(t *testing.T) {
	err := loadScript(t, "typed_unhashable.star", `
Person = typed.struct(name = typed.str)
{Person(name = "Ada"): True}
`)
	if err == nil || !strings.Contains(err.Error(), "unhashable type: typed.struct") {
		t.Fatalf("typed struct key error = %v, want unhashable type", err)
	}
}
