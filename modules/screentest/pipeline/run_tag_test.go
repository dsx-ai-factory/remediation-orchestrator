// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"strings"
	"testing"
)

func TestIsValidRunTag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		tag   string
		valid bool
	}{
		{name: "simple word", tag: "testing", valid: true},
		{name: "key:value", tag: "provider:aws", valid: true},
		{name: "allowed special chars", tag: "a.b-c_d", valid: true},
		{name: "value with special chars", tag: "key:val.ue-1", valid: true},
		{name: "exactly 128 chars", tag: strings.Repeat("a", 128), valid: true},
		{name: "empty string", tag: "", valid: false},
		{name: "whitespace only", tag: "  ", valid: false},
		{name: "contains space", tag: "has space", valid: false},
		{name: "special char @", tag: "@invalid", valid: false},
		{name: "empty key", tag: ":value", valid: false},
		{name: "empty value", tag: "key:", valid: false},
		{name: "dots only", tag: "...", valid: false},
		{name: "dots only value", tag: "key:...", valid: false},
		{name: "dots only key", tag: "...:value", valid: false},
		{name: "multiple colons", tag: "a:b:c", valid: false},
		{name: "exceeds 128 chars", tag: strings.Repeat("a", 129), valid: false},
		{name: "leading/trailing spaces trimmed valid", tag: "  testing  ", valid: true},
		{name: "padded tagging input", tag: "    tagging    ", valid: true},
		{name: "tab character", tag: "has\ttab", valid: false},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := IsValidRunTag(tt.tag)
			if got != tt.valid {
				t.Errorf("IsValidRunTag(%q) = %v, want %v", tt.tag, got, tt.valid)
			}
		})
	}
}
