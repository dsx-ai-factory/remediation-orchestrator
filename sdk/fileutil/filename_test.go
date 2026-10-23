// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package fileutil

import "testing"

func TestSafeFilename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{"nccl.log", "nccl.log"},
		{"  spaced.log  ", "spaced.log"},
		{"logs/run 1/out.txt", "out.txt"},
		{"../../.ssh/authorized_keys", "authorized_keys"},
		{`..\..\Users\x\evil.txt`, "evil.txt"},
		{"trailing/", "trailing"},
		{"", ""},
		{".", ""},
		{"..", ""},
		{"/", ""},
		{"../..", ""},
		{"a\nb.log", ""},
		{"tab\t.log", ""},
	} {
		if got := SafeFilename(tc.in); got != tc.want {
			t.Errorf("SafeFilename(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
