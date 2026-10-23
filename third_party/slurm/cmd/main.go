// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/moby/moby/client"
	"golang.org/x/crypto/ssh"

	slurm "github.com/dsx-ai-factory/remediation-orchestrator/third_party/slurm"
)

// checkAndCleanExisting checks for existing cluster resources and cleans them up if user agrees (or force is true)
func checkAndCleanExisting(name string, force bool) error {
	dockerClient, err := client.New(client.FromEnv)
	if err != nil {
		return fmt.Errorf("failed to create Docker client: %v", err)
	}
	defer dockerClient.Close()

	ctx := context.Background()

	containerFilters := make(client.Filters).Add("name", fmt.Sprintf("^%s-", regexp.QuoteMeta(name)))
	containerList, err := dockerClient.ContainerList(ctx, client.ContainerListOptions{
		All:     true,
		Filters: containerFilters,
	})
	if err != nil {
		return fmt.Errorf("failed to list containers: %v", err)
	}
	containers := containerList.Items

	networkName := fmt.Sprintf("%s-network", name)
	networkList, err := dockerClient.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return fmt.Errorf("failed to list networks: %v", err)
	}
	networks := networkList.Items

	networkExists := false
	for _, network := range networks {
		if network.Name == networkName {
			networkExists = true
			break
		}
	}

	if len(containers) > 0 || networkExists {
		slog.Info("Found existing MiniSlurm resources", "name", name)
		if len(containers) > 0 {
			slog.Info("Found containers", "count", len(containers))
		}
		if networkExists {
			slog.Info("Found network", "name", networkName)
		}

		if !force {
			slog.Info("Clean up existing resources? (y/n): ")
			var response string
			fmt.Scanln(&response)

			if response != "y" && response != "Y" {
				return fmt.Errorf("existing resources found, user chose not to clean up")
			}
		} else {
			slog.Info("Force mode enabled, cleaning up existing resources automatically")
		}

		slog.Info("Cleaning up containers...")
		for _, c := range containers {
			slog.Info("Removing container", "name", c.Names[0])
			_, err := dockerClient.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{
				Force:         true,
				RemoveVolumes: true,
			})
			if err != nil {
				slog.Warn("Failed to remove container", "name", c.Names[0], "error", err)
			}
		}

		if networkExists {
			slog.Info("Removing network", "name", networkName)
			_, err := dockerClient.NetworkRemove(ctx, networkName, client.NetworkRemoveOptions{})
			if err != nil {
				slog.Warn("Failed to remove network", "error", err)
			}
		}

		slog.Info("Cleanup complete")
	}

	return nil
}

// volumeSlice implements flag.Value so -v/--volume can be passed multiple times.
type volumeSlice []string

func (v *volumeSlice) String() string { return fmt.Sprintf("%v", []string(*v)) }
func (v *volumeSlice) Set(s string) error {
	*v = append(*v, s)
	return nil
}

func main() {
	var (
		workers      = flag.Int("workers", 4, "Number of worker nodes")
		hostHTTPPort = flag.Int("host-http-port", 8081, "Port to listen on for HTTP proxy on host")
		hostSSHPort  = flag.Int("host-ssh-port", 2223, "Port to listen on for SSH on host")
		name         = flag.String("name", "minislurm", "Name prefix for containers and network")
		image        = flag.String("image", "", "Docker image to use for Slurm nodes (default: use embedded image)")
		force        = flag.Bool("force", false, "Automatically clean up existing resources without prompting")
		privileged   = flag.Bool("privileged", false, "Run containers in privileged mode")
		knownHosts   = flag.String("known-hosts-file", "", "Write the controller's SSH host key to this dedicated file (replaced on each start)")
		volumes      volumeSlice
	)
	flag.Var(&volumes, "v", "Mount a volume on all nodes (host:container or host:container:ro); repeatable")
	flag.Var(&volumes, "volume", "Same as -v")
	flag.Parse()

	if err := slurm.ValidateImage(*image); err != nil {
		slog.Error("Invalid image selection", "error", err)
		os.Exit(1)
	}
	if err := validateOptions(*name, *workers, *hostSSHPort, *hostHTTPPort); err != nil {
		slog.Error("Invalid fixture options", "error", err)
		os.Exit(1)
	}

	if err := checkAndCleanExisting(*name, *force); err != nil {
		slog.Error("Failed to handle existing resources", "error", err)
		os.Exit(1)
	}

	ms := slurm.NewMiniSlurm(*name, *workers, *image, *hostSSHPort)
	ms.HostSSHPort = *hostSSHPort
	ms.HostHTTPPort = *hostHTTPPort
	ms.Privileged = *privileged
	ms.LoopbackOnly = true
	ms.Volumes = volumes
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, ms, *knownHosts); err != nil {
		slog.Error("MiniSlurm failed", "error", err)
		os.Exit(1)
	}
}

func validateOptions(name string, workers, sshPort, httpPort int) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`).MatchString(name) {
		return fmt.Errorf("name must be a nonempty Docker resource prefix, not a pattern")
	}
	if workers < 1 {
		return fmt.Errorf("workers must be positive")
	}
	if sshPort < 0 || sshPort > 65535 || httpPort < 0 || httpPort > 65535 {
		return fmt.Errorf("ports must be between 0 and 65535")
	}
	return nil
}

func run(ctx context.Context, ms *slurm.MiniSlurm, knownHosts string) error {
	defer ms.Stop()
	slog.Info("Starting MiniSlurm cluster", "name", ms.Name, "workers", ms.Workers)

	if err := ms.Start(ctx); err != nil {
		return fmt.Errorf("start cluster: %w", err)
	}

	slog.Info("Waiting for cluster to be ready...")
	if err := ms.WaitForReady(500 * time.Second); err != nil {
		return fmt.Errorf("wait for cluster: %w", err)
	}

	if knownHosts != "" {
		keys, err := ms.ExecController("sh", "-c", "cat /etc/ssh/ssh_host_*_key.pub")
		if err != nil {
			return fmt.Errorf("read controller SSH host keys: %w", err)
		}
		if err := writeKnownHosts(knownHosts, keys, ms.HostSSHPort); err != nil {
			return fmt.Errorf("write known hosts: %w", err)
		}
	}
	slog.Info("Starting proxy services...")
	if err := ms.StartProxy(); err != nil {
		return fmt.Errorf("start proxy: %w", err)
	}

	slog.Info("MiniSlurm cluster is running!")
	slog.Info("SSH direct exposed on", "address", fmt.Sprintf("127.0.0.1:%d", ms.HostSSHPort), "password", "minislurm")
	slog.Info("HTTP proxy available", "url", fmt.Sprintf("http://localhost:%d", ms.HostHTTPPort))
	slog.Info("Cluster info available", "url", fmt.Sprintf("http://localhost:%d/info", ms.HostHTTPPort))
	slog.Info("Using image", "image", ms.Image)

	<-ctx.Done()
	slog.Info("Received signal, stopping cluster...")
	return nil
}

// Read public keys through the trusted local Docker connection, not from
// an unauthenticated SSH network scan. Never write into a user's shared file.
func writeKnownHosts(filename, keys string, port int) error {
	// OpenSSH looks up bare hostnames when connecting to its default port.
	hosts := "localhost,127.0.0.1"
	if port != 22 {
		hosts = fmt.Sprintf("[localhost]:%d,[127.0.0.1]:%d", port, port)
	}
	var entries strings.Builder
	for line := range strings.SplitSeq(strings.TrimSpace(keys), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		publicKey, _, options, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			return fmt.Errorf("parse SSH host public key: %w", err)
		}
		if len(options) != 0 {
			return fmt.Errorf("SSH host public key must not include authorization options")
		}
		// Clients negotiate different host-key algorithms. Pin every offered
		// key so verification succeeds without trusting an unauthenticated key.
		fmt.Fprintf(&entries, "%s %s", hosts, ssh.MarshalAuthorizedKey(publicKey))
	}
	if entries.Len() == 0 {
		return fmt.Errorf("no SSH host public keys")
	}
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		return err
	}
	return os.WriteFile(filename, []byte(entries.String()), 0o600)
}
