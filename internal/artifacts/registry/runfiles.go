// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Small utility to handle when we are running under bazel and need to use runfiles.
package registry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// isBazelExecution indicates whether we're running under Bazel.
// Returns true for both bazel run (BUILD_WORKSPACE_DIRECTORY set) and bazel test (BAZEL_TEST set).
func isBazelExecution() bool {
	// BUILD_WORKSPACE_DIRECTORY: set by bazel run
	// BAZEL_TEST: set by bazel test
	// See: https://bazel.build/reference/test-encyclopedia#initial-conditions
	return os.Getenv("BUILD_WORKSPACE_DIRECTORY") != "" || os.Getenv("BAZEL_TEST") != ""
}

// setupBazelSymlinks creates a temporary directory with symlinks to runfile binaries.
// This creates a unified directory layout matching the container structure.
func setupBazelSymlinks() (string, error) {
	rf, err := runfiles.New()
	if err != nil {
		return "", fmt.Errorf("failed to initialize runfiles: %w", err)
	}

	tempDir, err := os.MkdirTemp("", "maestro-binaries-")
	if err != nil {
		return "", fmt.Errorf("failed to create temp directory: %w", err)
	}

	if binaryPaths == "" {
		return tempDir, nil
	}

	for _, runfilePath := range strings.Fields(binaryPaths) {
		filename := filepath.Base(runfilePath)
		if filename == "" {
			continue
		}

		packagePath := extractPackagePath(runfilePath, filename)

		absPath, err := rf.Rlocation(runfilePath)
		if err != nil {
			continue
		}

		// Create symlink matching container layout: tempDir/package/filename
		targetPath := filepath.Join(tempDir, packagePath, filename)
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			continue
		}

		if err := os.Symlink(absPath, targetPath); err != nil {
			continue
		}
	}

	return tempDir, nil
}
