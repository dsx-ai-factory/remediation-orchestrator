// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package registry

import (
	"context"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

func TestFileSourceIsNotGloballyRegisteredByImport(t *testing.T) {
	_, err := scriptrt.NewFile("artifact", FileSourceName, "missing-checksum").Open(context.Background())
	if err == nil {
		t.Fatal("expected artifacts file source to be absent from the global registry")
	}
	if !strings.Contains(err.Error(), `file source "artifacts" is not registered`) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRegistry(t *testing.T) {
	if Default == nil {
		t.Fatal("Default store is nil")
	}

	binaries := Default.ListBinaries()
	for _, baseName := range binaries {
		platforms, err := Default.ListPlatforms(baseName)
		if err != nil {
			t.Errorf("Failed to list platforms for %q: %v", baseName, err)
			continue
		}

		for _, platform := range platforms {
			t.Run(baseName+"_"+platform, func(t *testing.T) {
				path, checksum, err := Default.GetBinary(baseName, platform)
				if err != nil {
					t.Errorf("Failed to get binary %q for platform %q: %v", baseName, platform, err)
					return
				}

				if path == "" {
					t.Errorf("Binary %q for platform %q returned empty path", baseName, platform)
				}

				if checksum == "" {
					t.Errorf("Binary %q for platform %q returned empty checksum", baseName, platform)
				}
			})
		}
	}
}

func TestRegistryNotEmpty(t *testing.T) {
	if Default == nil {
		t.Fatal("Default store is nil")
	}

	binaries := Default.ListBinaries()
	if len(binaries) == 0 {
		t.Error("Expected registry to contain binaries, but got empty list")
	}
}

// Break caught: republishing the retired provider log collector after the
// shared workflow implementation becomes the sole supported path.
func TestRegistryDoesNotPublishRetiredProviderLogCollector(t *testing.T) {
	for _, name := range Default.ListBinaries() {
		if name == "logcollection" {
			t.Fatalf("artifact registry publishes retired binary %q", name)
		}
	}
}

func TestGetNonExistentBinary(t *testing.T) {
	if Default == nil {
		t.Fatal("Default store is nil")
	}

	_, _, err := Default.GetBinary("nonexistent", "linux_x86_64")
	if err == nil {
		t.Error("Expected error for non-existent binary, got nil")
	}
}

func TestGetNonExistentPlatform(t *testing.T) {
	if Default == nil {
		t.Fatal("Default store is nil")
	}

	binaries := Default.ListBinaries()
	if len(binaries) == 0 {
		t.Skip("No binaries in registry")
	}

	baseName := binaries[0]

	_, _, err := Default.GetBinary(baseName, "nonexistent_platform")
	if err == nil {
		t.Error("Expected error for non-existent platform, got nil")
	}
}

func TestParseNameAndPlatform(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		wantBaseName string
		wantPlatform string
	}{
		{
			name:         "simple binary with platform",
			input:        "hello_bin_linux_x86_64",
			wantBaseName: "hello_bin",
			wantPlatform: "linux_x86_64",
		},
		{
			name:         "binary with underscores in name",
			input:        "my_tool_bin_macos_arm64",
			wantBaseName: "my_tool_bin",
			wantPlatform: "macos_arm64",
		},
		{
			name:         "complex name with multiple underscores",
			input:        "very_long_tool_name_bin_linux_arm64",
			wantBaseName: "very_long_tool_name_bin",
			wantPlatform: "linux_arm64",
		},
		{
			name:         "unknown platform",
			input:        "hello_bin_windows_x86_64",
			wantBaseName: "hello_bin_windows_x86_64",
			wantPlatform: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotBase, gotPlatform := parseNameAndPlatform(tt.input)
			if gotBase != tt.wantBaseName || gotPlatform != tt.wantPlatform {
				t.Errorf("parseNameAndPlatform(%q) = (%q, %q), want (%q, %q)",
					tt.input, gotBase, gotPlatform, tt.wantBaseName, tt.wantPlatform)
			}
		})
	}
}

func TestExtractPackagePath(t *testing.T) {
	tests := []struct {
		name        string
		runfilePath string
		filename    string
		want        string
	}{
		{
			name:        "standard hello example",
			runfilePath: "_main/internal/artifacts/examples/hello/hello_bin_linux_x86_64",
			filename:    "hello_bin_linux_x86_64",
			want:        "internal/artifacts/examples/hello",
		},
		{
			name:        "nested package",
			runfilePath: "_main/pkg/subpkg/tool/tool_bin_macos_arm64",
			filename:    "tool_bin_macos_arm64",
			want:        "pkg/subpkg/tool",
		},
		{
			name:        "single level",
			runfilePath: "_main/hello/hello_bin_linux_x86_64",
			filename:    "hello_bin_linux_x86_64",
			want:        "hello",
		},
		{
			name:        "deeply nested",
			runfilePath: "_main/a/b/c/d/e/f/binary_bin_linux_x86_64",
			filename:    "binary_bin_linux_x86_64",
			want:        "a/b/c/d/e/f",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractPackagePath(tt.runfilePath, tt.filename)
			if got != tt.want {
				t.Errorf("extractPackagePath(%q, %q) = %q, want %q", tt.runfilePath, tt.filename, got, tt.want)
			}
		})
	}
}
