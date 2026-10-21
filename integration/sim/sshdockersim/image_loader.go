// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package sshdockersim

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// imageLoaderScript is set by Bazel x_defs to point to the OCI image loader script.
var imageLoaderScript string

const (
	imageName = "ssh_server"
	imageTag  = "noble"
)

var (
	imageLoadOnce sync.Once
	imageLoadErr  error
)

// ensureImageLoaded checks if the SSH server image is available in Docker.
// If not, it loads the image from the Bazel-built tarball.
// This is called once per test run, with subsequent calls being no-ops.
func ensureImageLoaded(t *testing.T) error {
	imageLoadOnce.Do(func() {
		imageLoadErr = loadImageIfNeeded(t)
	})
	return imageLoadErr
}

// loadImageIfNeeded checks if the image exists and loads it if necessary.
func loadImageIfNeeded(t *testing.T) error {
	// Check if image already exists in Docker
	if imageExists(t) {
		t.Logf("SSH server image %s:%s already loaded", imageName, imageTag)
		return nil
	}

	t.Logf("SSH server image %s:%s not found, loading from Bazel...", imageName, imageTag)

	// Locate the loader script using runfiles
	loaderPath, err := runfiles.Rlocation(imageLoaderScript)
	if err != nil {
		return fmt.Errorf("failed to locate image loader script: %w", err)
	}

	// Execute the loader script to load the image into Docker
	cmd := exec.CommandContext(t.Context(), loaderPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		// If the error is that the image already exists, it's a race condition
		// with another test process. We can ignore the error if the image is now present.
		if strings.Contains(string(output), "already exists") {
			t.Logf("Image load failed because it already exists, verifying presence...")
			if imageExists(t) {
				t.Logf("Image %s:%s is present, continuing.", imageName, imageTag)
				return nil
			}
		}
		return fmt.Errorf("failed to load image: %w\nOutput: %s", err, string(output))
	}

	t.Logf("Successfully loaded SSH server image: %s", strings.TrimSpace(string(output)))

	// Verify the image was loaded
	if !imageExists(t) {
		return fmt.Errorf("image load script completed but image %s:%s not found in Docker", imageName, imageTag)
	}

	return nil
}

// imageExists checks if the SSH server image is available in Docker.
func imageExists(t *testing.T) bool {
	cmd := exec.CommandContext(t.Context(), "docker", "images", "-q", fmt.Sprintf("%s:%s", imageName, imageTag))
	output, err := cmd.Output()
	if err != nil {
		t.Logf("Warning: failed to check if image exists: %v", err)
		return false
	}
	return len(strings.TrimSpace(string(output))) > 0
}
