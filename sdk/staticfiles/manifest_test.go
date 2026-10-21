// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package staticfiles

import (
	"reflect"
	"testing"
)

func TestStyleFiles(t *testing.T) {
	tests := []struct {
		name     string
		manifest ViteManifest
		entry    string
		want     []string
	}{
		{
			name: "collects the stylesheet attached to the entry chunk",
			manifest: ViteManifest{
				"screen_test_metrics.tsx": {
					File: "assets/screen_test_metrics-a.js",
					CSS:  []string{"assets/screen_test_metrics-b.css"},
				},
			},
			entry: "screen_test_metrics.tsx",
			want:  []string{"assets/screen_test_metrics-b.css"},
		},
		{
			name: "collects imported chunk stylesheets before the entry's own",
			manifest: ViteManifest{
				"screen_test_metrics.tsx": {
					File:    "assets/screen_test_metrics-a.js",
					CSS:     []string{"assets/screen_test_metrics-b.css"},
					Imports: []string{"_crosshair-plugin.js"},
				},
				"_crosshair-plugin.js": {
					File: "assets/crosshair-plugin-c.js",
					CSS:  []string{"assets/crosshair-plugin-d.css"},
				},
			},
			entry: "screen_test_metrics.tsx",
			want: []string{
				"assets/crosshair-plugin-d.css",
				"assets/screen_test_metrics-b.css",
			},
		},
		{
			name: "leaves out a stylesheet another entry pulls in",
			manifest: ViteManifest{
				"a.tsx": {File: "assets/a.js", CSS: []string{"assets/a.css"}},
				"b.tsx": {File: "assets/b.js", CSS: []string{"assets/b.css"}},
			},
			entry: "a.tsx",
			want:  []string{"assets/a.css"},
		},
		{
			name: "links a stylesheet shared by two imported chunks once",
			manifest: ViteManifest{
				"a.tsx": {
					File:    "assets/a.js",
					Imports: []string{"_left.js", "_right.js"},
				},
				"_left.js":  {File: "assets/left.js", CSS: []string{"assets/shared.css"}},
				"_right.js": {File: "assets/right.js", CSS: []string{"assets/shared.css"}},
			},
			entry: "a.tsx",
			want:  []string{"assets/shared.css"},
		},
		{
			name: "walks a chunk that imports itself only once",
			manifest: ViteManifest{
				"a.tsx": {
					File:    "assets/a.js",
					CSS:     []string{"assets/a.css"},
					Imports: []string{"a.tsx"},
				},
			},
			entry: "a.tsx",
			want:  []string{"assets/a.css"},
		},
		{
			name: "leaves out dynamically imported stylesheets",
			manifest: ViteManifest{
				"a.tsx": {
					File:           "assets/a.js",
					DynamicImports: []string{"_lazy.js"},
				},
				"_lazy.js": {File: "assets/lazy.js", CSS: []string{"assets/lazy.css"}},
			},
			entry: "a.tsx",
			want:  nil,
		},
		{
			name: "an entry that is itself a stylesheet is not a chunk stylesheet",
			manifest: ViteManifest{
				"tailwind.css": {File: "assets/tailwind-a.css"},
			},
			entry: "tailwind.css",
			want:  nil,
		},
		{
			name:     "an entry the build never emitted has no stylesheets",
			manifest: ViteManifest{"a.tsx": {File: "assets/a.js"}},
			entry:    "missing.tsx",
			want:     nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := StyleFiles(tt.manifest, tt.entry)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("StyleFiles(%q) = %v, want %v", tt.entry, got, tt.want)
			}
		})
	}
}

func TestManifestLookupReportsStyleFiles(t *testing.T) {
	lookup := NewManifestLookup(ViteManifest{
		"bundle.js": {
			File: "assets/bundle-a.js",
			CSS:  []string{"assets/bundle-b.css"},
		},
		"other.js": {
			File: "assets/other-a.js",
			CSS:  []string{"assets/other-b.css"},
		},
	})

	if got, want := lookup.GetOutputFile("bundle.js"), "assets/bundle-a.js"; got != want {
		t.Errorf("GetOutputFile() = %q, want %q", got, want)
	}

	want := []string{"assets/bundle-b.css"}
	if got := lookup.GetStyleFiles("bundle.js"); !reflect.DeepEqual(got, want) {
		t.Errorf("GetStyleFiles() = %v, want %v", got, want)
	}
}
