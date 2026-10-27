// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"strings"
	"testing"
)

func TestHostGPUResetDiagnosticTail(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, stdout, stderr, want string }{
		{"empty", " ", "\n", ""},
		{"4095", strings.Repeat("a", 4095), "", strings.Repeat("a", 4095)},
		{"4096", strings.Repeat("a", 4096), "", strings.Repeat("a", 4096)},
		{"4097", "b" + strings.Repeat("a", 4096), "", strings.Repeat("a", 4096)},
		{"byte boundary", "é" + strings.Repeat("a", 4095), "", string([]byte{0xa9}) + strings.Repeat("a", 4095)},
		{"join and trim", "  first ", " second  ", "first \n second"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := gpuResetCommandDetails(tc.stdout, tc.stderr); got != tc.want {
				t.Fatalf("detail bytes=%x want=%x", got, tc.want)
			}
		})
	}
}

func TestGPUResetServiceValidation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", "-option", "a b", "a;touch", strings.Repeat("a", 256)} {
		name := name
		t.Run("invalid_"+name, func(t *testing.T) {
			t.Parallel()
			if _, err := gpuResetServiceCandidates([]string{name}); err == nil {
				t.Fatal("accepted invalid service")
			}
		})
	}
	for _, name := range []string{"a.service", "a@b", "a:b", "a_b", "a-b", strings.Repeat("a", 255)} {
		name := name
		t.Run("valid_"+name, func(t *testing.T) {
			t.Parallel()
			if _, err := gpuResetServiceCandidates([]string{name}); err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, err := gpuResetServiceCandidates(make([]string, 17)); err == nil || err.Error() != "GPU reset accepts at most 16 additional services" {
		t.Fatalf("limit=%v", err)
	}
}
