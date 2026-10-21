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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// configureKnownHosts creates a known_hosts file with the host keys from all containers.
// This allows tests to verify host key checking if needed (though most tests use
// allow_insecure_host_key for simplicity).
func (s *SSHDockerSimulator) configureKnownHosts(t *testing.T) error {
	s.KnownHostsPath = filepath.Join(s.tempDir, "known_hosts")

	var knownHostsContent strings.Builder

	// Get host keys from all containers in parallel
	type hostKeyResult struct {
		container *SSHContainer
		hostKey   string
		err       error
	}

	resultsCh := make(chan hostKeyResult, len(s.containers))

	// Get host keys in parallel for all containers
	ctx := t.Context()
	for _, container := range s.containers {
		go func(c *SSHContainer) {
			hostKey, err := getHostKey(ctx, c.Container)
			resultsCh <- hostKeyResult{c, hostKey, err}
		}(container)
	}

	// Collect all results
	results := make([]hostKeyResult, 0, len(s.containers))
	for i := 0; i < len(s.containers); i++ {
		results = append(results, <-resultsCh)
	}

	// Process results and check for errors
	for _, result := range results {
		if result.err != nil {
			return fmt.Errorf("failed to get host key for %s: %w", result.container.Address, result.err)
		}

		// Add entries for both external address and internal IP
		fmt.Fprintf(&knownHostsContent, "%s %s\n", result.container.Address, result.hostKey)
		fmt.Fprintf(&knownHostsContent, "[%s]:22 %s\n", result.container.ContainerIP, result.hostKey)
	}

	// Write known_hosts file
	if err := os.WriteFile(s.KnownHostsPath, []byte(knownHostsContent.String()), 0o644); err != nil {
		return fmt.Errorf("failed to write known_hosts file: %w", err)
	}

	t.Logf("Created known_hosts file: %s", s.KnownHostsPath)
	return nil
}
