// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package staticurl

import (
	"context"
	"testing"
)

// mockHashLookup provides predictable hashes for testing
type mockHashLookup struct {
	hashes map[string]string
}

func (m *mockHashLookup) GetFileHash(filename string) string {
	return m.hashes[filename]
}

func TestGetHashedURL(t *testing.T) {
	tests := []struct {
		name     string
		filename string
		hash     string
		want     string
	}{
		{
			name:     "basic js file",
			filename: "bundle.min.js",
			hash:     `"abcd1234567890ef"`,
			want:     "bundle.min.abcd1234.js",
		},
		{
			name:     "global web components js file",
			filename: "global_web_components.min.js",
			hash:     `"abcd1234567890ef"`,
			want:     "global_web_components.min.abcd1234.js",
		},
		{
			name:     "css file",
			filename: "styles.css",
			hash:     `"1234567890abcdef"`,
			want:     "styles.12345678.css",
		},
		{
			name:     "no extension",
			filename: "favicon",
			hash:     `"fedcba0987654321"`,
			want:     "favicon.fedcba09",
		},
		{
			name:     "multiple extensions",
			filename: "webcomponent_bundle.min.js",
			hash:     `"aabbccdd11223344"`,
			want:     "webcomponent_bundle.min.aabbccdd.js",
		},
		{
			name:     "no hash returns original",
			filename: "missing.js",
			hash:     "",
			want:     "missing.js",
		},
		{
			name:     "short hash",
			filename: "short.js",
			hash:     `"abc"`,
			want:     "short.abc.js",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lookup := &mockHashLookup{
				hashes: map[string]string{
					tt.filename: tt.hash,
				},
			}
			provider := NewProvider(lookup)

			got := provider.GetHashedURL(tt.filename)
			if got != tt.want {
				t.Errorf("GetHashedURL(%q) = %q, want %q", tt.filename, got, tt.want)
			}
		})
	}
}

func TestContextIntegration(t *testing.T) {
	lookup := &mockHashLookup{
		hashes: map[string]string{
			"test.js": `"12345678abcdef00"`,
		},
	}
	provider := NewProvider(lookup)

	// Test context injection and retrieval
	ctx := NewContext(context.Background(), provider)
	retrievedProvider := FromContext(ctx)

	got := retrievedProvider.GetHashedURL("test.js")
	want := "test.12345678.js"

	if got != want {
		t.Errorf("Context roundtrip: got %q, want %q", got, want)
	}
}

func TestFromContextWithoutProvider(t *testing.T) {
	// Should return a provider that returns original filenames
	provider := FromContext(context.Background())

	got := provider.GetHashedURL("test.js")
	want := "test.js"

	if got != want {
		t.Errorf("FromContext without provider: got %q, want %q", got, want)
	}
}

// mockManifestLookup resolves a fixed manifest for testing.
type mockManifestLookup struct {
	outputFiles map[string]string
	styleFiles  map[string][]string
}

func (m *mockManifestLookup) GetOutputFile(filename string) string {
	return m.outputFiles[filename]
}

func (m *mockManifestLookup) GetStyleFiles(entry string) []string {
	return m.styleFiles[entry]
}

func TestGetStyleURLs(t *testing.T) {
	manifest := &mockManifestLookup{
		outputFiles: map[string]string{"bundle.js": "assets/bundle-abc123.js"},
		styleFiles: map[string][]string{
			"bundle.js": {"assets/crosshair-plugin-def456.css"},
		},
	}
	provider := NewManifestProvider(manifest, &mockHashLookup{})

	want := []string{"assets/crosshair-plugin-def456.css"}
	got := provider.GetStyleURLs("bundle.js")
	if len(got) != len(want) || got[0] != want[0] {
		t.Errorf("GetStyleURLs() = %v, want %v", got, want)
	}

	if got := provider.GetStyleURLs("other.js"); got != nil {
		t.Errorf("GetStyleURLs(other.js) = %v, want nil", got)
	}
}

func TestGetStyleURLsWithoutManifest(t *testing.T) {
	// A hash-backed provider serves files templates name themselves, so it has
	// no chunk stylesheets to report.
	provider := NewProvider(&mockHashLookup{})

	if got := provider.GetStyleURLs("bundle.js"); got != nil {
		t.Errorf("GetStyleURLs() = %v, want nil", got)
	}
}
