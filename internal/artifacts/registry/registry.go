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
	"os"
	"strings"
)

var (
	// Populated by x_defs at build time
	binaryPaths                   string
	containerHostBinaryPathPrefix string
	binarySuffix                  string
	platforms                     string

	// Default is the default Store implementation
	Default Store
)

func init() {
	var baseDir string
	var err error

	// Determine base directory based on environment
	if isBazelExecution() {
		// Running under Bazel: create symlink tree
		baseDir, err = setupBazelSymlinks()
		if err != nil {
			// // Fallback to empty temp dir on error
			baseDir, _ = os.MkdirTemp("", "maestro-binaries-")
		}
	} else {
		// Running in container: use standard path
		baseDir = containerHostBinaryPathPrefix
	}

	Default, err = NewDiskStore(baseDir)
	if err != nil {
		// If store creation fails, create empty store
		Default = &DiskStore{
			baseDir:       baseDir,
			index:         make(map[string]map[string]string),
			cas:           make(map[string]string),
			checksumIndex: make(map[string]map[string]string),
		}
	}
}

// Platforms returns the list of supported platforms as defined at build time.
// Returns empty slice if platforms were not configured.
func Platforms() []string {
	if platforms == "" {
		return nil
	}
	return strings.Fields(platforms)
}

// extractPackagePath extracts the package path from a runfile path.
// Example: "_main/.../hello/hello_bin_linux_x86_64" -> ".../hello"
func extractPackagePath(runfilePath, filename string) string {
	// Remove _main/ prefix
	p := strings.TrimPrefix(runfilePath, "_main/")
	// Remove filename
	p = strings.TrimSuffix(p, "/"+filename)
	return p
}

// parseNameAndPlatform splits a binary name into base name and platform.
// Uses the platforms list from build config to identify platform suffix.
// Examples:
//   - "hello_bin_linux_x86_64" -> "hello_bin", "linux_x86_64"
//   - "my_tool_macos_arm64" -> "my_tool", "macos_arm64"
//   - "foo_windows_arm64" -> "foo", "windows_arm64"
func parseNameAndPlatform(name string) (baseName, platform string) {
	// Check if name ends with any known platform
	knownPlatforms := Platforms()
	for _, p := range knownPlatforms {
		suffix := "_" + p
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix), p
		}
	}

	// No known platform found, treat entire name as base with empty platform
	return name, ""
}
