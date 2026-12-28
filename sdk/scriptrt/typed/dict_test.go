// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package typed

import (
	"strings"
	"testing"
)

func TestDictValidatesKeysAndValues(t *testing.T) {
	script := `
Metadata = typed.struct(
	labels = typed.dict(typed.str, typed.int),
)

def check():
	metadata = Metadata(labels = {"rack": 1, "row": 2})
	if metadata.labels["rack"] != 1:
		fail("wrong dict value")

check()
`

	if err := loadScript(t, "typed_dict.star", script); err != nil {
		t.Fatal(err)
	}
}

func TestDictRejectsInvalidContractsAndValues(t *testing.T) {
	tests := []struct {
		name       string
		script     string
		wantErrSub string
	}{
		{
			name:       "missing value contract",
			script:     `typed.dict(typed.str)`,
			wantErrSub: "want key and value contracts",
		},
		{
			name:       "key is not contract",
			script:     `typed.dict("str", typed.int)`,
			wantErrSub: "key must be a typed contract, got string",
		},
		{
			name:       "value is not contract",
			script:     `typed.dict(typed.str, "int")`,
			wantErrSub: "value must be a typed contract, got string",
		},
		{
			name: "value is not dict",
			script: `
Metadata = typed.struct(labels = typed.dict(typed.str, typed.int))
Metadata(labels = [])
`,
			wantErrSub: "typed.struct.labels: expected typed.dict(typed.str, typed.int), got list",
		},
		{
			name: "key has wrong type",
			script: `
Metadata = typed.struct(labels = typed.dict(typed.str, typed.int))
Metadata(labels = {1: 2})
`,
			wantErrSub: "typed.struct.labels key: expected typed.str, got int",
		},
		{
			name: "value has wrong type",
			script: `
Metadata = typed.struct(labels = typed.dict(typed.str, typed.int))
Metadata(labels = {"rack": "one"})
`,
			wantErrSub: `typed.struct.labels["rack"]: expected typed.int, got string`,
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
