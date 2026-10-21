// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
