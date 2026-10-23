// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package shellquote

import "testing"

func TestQuote(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "plain",
			value: "artifact_tool",
			want:  "'artifact_tool'",
		},
		{
			name:  "spaces",
			value: "/tmp/artifact tool",
			want:  "'/tmp/artifact tool'",
		},
		{
			name:  "single quote",
			value: "/tmp/artifact_tool/a'b",
			want:  `'/tmp/artifact_tool/a'\''b'`,
		},
		{
			name:  "command substitution",
			value: "/tmp/artifact_tool/$(whoami)",
			want:  "'/tmp/artifact_tool/$(whoami)'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Quote(tt.value); got != tt.want {
				t.Fatalf("Quote(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}
