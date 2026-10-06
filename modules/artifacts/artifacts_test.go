// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package artifacts

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/artifacts/registry"
)

func TestModuleFileSourceSpecs(t *testing.T) {
	specs := (&Module{}).FileSourceSpecs()
	if len(specs) != 1 {
		t.Fatalf("expected 1 file source spec, got %d", len(specs))
	}
	if specs[0].Name != registry.FileSourceName {
		t.Fatalf("expected source name %q, got %q", registry.FileSourceName, specs[0].Name)
	}
	if specs[0].Source == nil {
		t.Fatal("expected nonnil file source")
	}
}

func TestNormalizePlatform(t *testing.T) {
	tests := []struct {
		name     string
		osName   string
		archName string
		want     string
	}{
		{
			name:     "Linux x86_64",
			osName:   "Linux",
			archName: "x86_64",
			want:     "linux_x86_64",
		},
		{
			name:     "Linux amd64",
			osName:   "Linux",
			archName: "amd64",
			want:     "linux_x86_64",
		},
		{
			name:     "Linux aarch64",
			osName:   "Linux",
			archName: "aarch64",
			want:     "linux_arm64",
		},
		{
			name:     "Darwin arm64",
			osName:   "Darwin",
			archName: "arm64",
			want:     "macos_arm64",
		},
		{
			name:     "Darwin x86_64",
			osName:   "Darwin",
			archName: "x86_64",
			want:     "macos_x86_64",
		},
		{
			name:     "Linux arm64",
			osName:   "Linux",
			archName: "arm64",
			want:     "linux_arm64",
		},
		{
			name:     "lowercase input",
			osName:   "linux",
			archName: "x86_64",
			want:     "linux_x86_64",
		},
		{
			name:     "mixed case",
			osName:   "LINUX",
			archName: "X86_64",
			want:     "linux_x86_64",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizePlatform(tt.osName, tt.archName)
			if got != tt.want {
				t.Errorf("normalizePlatform(%q, %q) = %q, want %q", tt.osName, tt.archName, got, tt.want)
			}
		})
	}
}
