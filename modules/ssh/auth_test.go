// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/sshdockersim"
)

// authSetup starts one Docker SSH container and returns just the simulator.
// Each subtest constructs its own sshActivities with the auth config under test.
func authSetup(t *testing.T) *sshdockersim.SSHDockerSimulator {
	t.Helper()
	sim, err := sshdockersim.NewSSHDockerSimulator(
		sshdockersim.WithContainers("target"),
		sshdockersim.WithUsername("executive"),
		sshdockersim.WithGroupName("c-suite"),
	)
	if err != nil {
		t.Fatalf("failed to create simulator: %v", err)
	}
	if err := sim.Start(t); err != nil {
		t.Fatalf("failed to start simulator: %v", err)
	}
	return sim
}

// runWhoami calls executeActivity with the given sshActivities and returns stdout.
func runWhoami(t *testing.T, sa *sshActivities, host string) (string, error) {
	t.Helper()
	var env testsuite.WorkflowTestSuite
	activityEnv := env.NewTestActivityEnvironment()
	activityEnv.RegisterActivity(sa.executeActivity)

	val, err := activityEnv.ExecuteActivity(sa.executeActivity, executeActivityArgs{
		Host:    host,
		Command: "whoami",
	})
	if err != nil {
		return "", err
	}
	var result executeActivityResult
	if err := val.Get(&result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	return strings.TrimSpace(result.Stdout), nil
}

func TestKeyAuth(t *testing.T) {
	t.Parallel()

	sim := authSetup(t)
	host := sim.GetContainerAddress("target")

	t.Run("ED25519 private key authenticates successfully", func(t *testing.T) {
		t.Parallel()
		sa := &sshActivities{
			metrics: NewMetrics("test"),
			config: ModuleConfig{
				User:           sim.Username,
				ConnectTimeout: 30 * time.Second,
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {
						IdentityFile:   sim.PrivateKeyPath,
						KnownHostsFile: knownHosts(""),
					},
				},
			},
		}
		got, err := runWhoami(t, sa, host)
		if err != nil {
			t.Fatalf("key auth failed: %v", err)
		}
		if got != sim.Username {
			t.Errorf("whoami = %q, want %q", got, sim.Username)
		}
	})

	t.Run("non-existent key path returns error before dialing", func(t *testing.T) {
		t.Parallel()
		sa := &sshActivities{
			metrics: NewMetrics("test"),
			config: ModuleConfig{
				User:           sim.Username,
				ConnectTimeout: 30 * time.Second,
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {
						IdentityFile:   "/nonexistent/id_ed25519",
						KnownHostsFile: knownHosts(""),
					},
				},
			},
		}
		_, err := runWhoami(t, sa, host)
		if err == nil {
			t.Fatal("expected error for missing key file, got nil")
		}
	})

	t.Run("wrong key is rejected by sshd", func(t *testing.T) {
		t.Parallel()
		// Generate a fresh key pair that is NOT in the container's authorized_keys.
		dir := t.TempDir()
		wrongKeyPath := dir + "/wrong_id_ed25519"
		wrongPubPath := dir + "/wrong_id_ed25519.pub"
		if err := sshdockersim.GenerateSSHKeyPair(wrongKeyPath, wrongPubPath); err != nil {
			t.Fatalf("generate wrong key pair: %v", err)
		}

		sa := &sshActivities{
			metrics: NewMetrics("test"),
			config: ModuleConfig{
				User:           sim.Username,
				ConnectTimeout: 30 * time.Second,
				ClientOptions: map[string]*ClientOptions{
					clientOptionsNameDefault: {
						IdentityFile:   wrongKeyPath,
						KnownHostsFile: knownHosts(""),
					},
				},
			},
		}
		_, err := runWhoami(t, sa, host)
		if err == nil {
			t.Fatal("expected auth failure for wrong key, got nil")
		}
	})
}

func TestDialAddressReachesSimulatorForAnyHost(t *testing.T) {
	t.Parallel()

	sim := authSetup(t)
	sa := &sshActivities{
		metrics: NewMetrics("test"),
		config: ModuleConfig{
			User:           sim.Username,
			ConnectTimeout: 30 * time.Second,
			DialAddress:    sim.GetContainerAddress("target"),
			ClientOptions: map[string]*ClientOptions{
				clientOptionsNameDefault: {
					IdentityFile:   sim.PrivateKeyPath,
					KnownHostsFile: knownHosts(""),
				},
			},
		},
	}
	got, err := runWhoami(t, sa, "node1.invalid")
	if err != nil {
		t.Fatalf("executeActivity() error = %v", err)
	}
	if got != sim.Username {
		t.Errorf("whoami = %q, want %q", got, sim.Username)
	}
}
