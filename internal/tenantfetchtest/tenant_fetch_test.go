// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantfetchtest

import (
	"slices"
	"testing"
	"testing/fstest"
)

func TestRawFetchLines(t *testing.T) {
	for _, tt := range []struct {
		name, source string
		want         []int
	}{
		{"global", `fetch("/")`, []int{1}},
		{"window", `window.fetch("/")`, []int{1}},
		{"globalThis", `globalThis.fetch("/")`, []int{1}},
		{"other client", `client.fetch("/")`, []int{1}},
		{"nested maestro", `client.maestro.fetch("/")`, []int{1}},
		{"nested window", `client.window.maestro.fetch("/")`, []int{1}},
		{"tenant", `window.maestro.fetch("/")`, nil},
		{"alias", `maestro.fetch("/")`, nil},
		{"multiline", "window.maestro\n .fetch(\"/\")", nil},
		{"mixed", "maestro.fetch(\"/\")\nfetch(\"/\")", []int{2}},
		{"comment", `// fetch("/")`, []int{1}},
		{"string example", `"fetch('/')"`, []int{1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := rawFetchLines(tt.source); !slices.Equal(got, tt.want) {
				t.Fatalf("rawFetchLines() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRawFetchLinesFS(t *testing.T) {
	AssertFS(t, fstest.MapFS{
		"templates/page.html": {Data: []byte(`<script>window.maestro.fetch("/api/example")</script>`)},
	})
}
