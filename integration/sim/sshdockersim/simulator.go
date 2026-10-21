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
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/network"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"golang.org/x/crypto/ssh"
)

// Option configures an SSHDockerSimulator.
type Option func(*SSHDockerSimulator)

// WithContainers specifies the names of containers to create.
// Example: WithContainers("jumpbox", "target")
func WithContainers(names ...string) Option {
	return func(s *SSHDockerSimulator) {
		s.containerNames = append(s.containerNames, names...)
	}
}

// WithJumpbox enables jumpbox/bastion host configuration.
// This should be used with WithContainers to specify which container acts as the jumpbox.
// Example: WithContainers("jumpbox", "target"), WithJumpbox("jumpbox")
func WithJumpbox(name string) Option {
	return func(s *SSHDockerSimulator) {
		s.jumpboxName = name
	}
}

// WithSimpleJumpboxSetup configures the simulator to create jumpbox and target containers.
// This is a convenience option equivalent to WithContainers("jumpbox", "target") + WithJumpbox("jumpbox").
func WithSimpleJumpboxSetup() Option {
	return func(s *SSHDockerSimulator) {
		WithContainers("jumpbox", "target")(s)
		WithJumpbox("jumpbox")(s)
	}
}

// WithInitScript appends custom bash script content to the container initialization.
// This runs after SSH server setup but before sshd starts.
// Useful for creating additional users, files, or directories for testing.
func WithInitScript(script string) Option {
	return func(s *SSHDockerSimulator) {
		s.customInitScript = script
	}
}

func WithUsername(username string) Option {
	return func(s *SSHDockerSimulator) {
		s.Username = username
	}
}

func WithGroupName(groupName string) Option {
	return func(s *SSHDockerSimulator) {
		s.GroupName = groupName
	}
}

// SSHDockerSimulator manages real SSH containers using testcontainers.
// It provides realistic SSH testing by running actual sshd instances.
type SSHDockerSimulator struct {
	// Configuration
	Username         string
	Password         string
	GroupName        string // Optional group to create in containers
	jumpboxName      string // Name of container to use as jumpbox (empty = no jumpbox)
	customInitScript string // Custom bash script to append to container init

	// Container references by name
	containers map[string]*SSHContainer

	// SSH key paths
	PrivateKeyPath string
	PublicKeyPath  string
	KnownHostsPath string

	// Internal state
	tempDir        string
	containerNames []string
	mu             sync.Mutex
	started        bool
}

// SSHContainer represents a single SSH-enabled container.
type SSHContainer struct {
	Container   testcontainers.Container
	SSHPort     network.Port
	Host        string
	MappedPort  network.Port
	Address     string // host:port for external connections
	ContainerIP string // Internal IP for jumpbox routing
	Username    string
	Password    string
}

// NewSSHDockerSimulator creates a new SSH simulator.
// You must specify containers using WithContainers() or WithSimpleJumpboxSetup().
func NewSSHDockerSimulator(opts ...Option) (*SSHDockerSimulator, error) {
	s := &SSHDockerSimulator{
		Username:   "testuser",
		Password:   "testpass123",
		GroupName:  "maestro-svc-users", // Default group for ssh.bash tests
		containers: make(map[string]*SSHContainer),
	}

	for _, opt := range opts {
		opt(s)
	}

	if len(s.containerNames) == 0 {
		return nil, fmt.Errorf("no containers specified; use WithContainers() or WithSimpleJumpboxSetup()")
	}

	return s, nil
}

// Start launches the SSH containers.
func (s *SSHDockerSimulator) Start(t *testing.T) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.started {
		return nil
	}

	// Ensure SSH server image is loaded into Docker
	if err := ensureImageLoaded(t); err != nil {
		return fmt.Errorf("failed to load SSH server image: %w", err)
	}

	// Create temporary directory for SSH keys and known_hosts
	tempDir, err := os.MkdirTemp("", "sshdockersim_*")
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	s.tempDir = tempDir

	t.Logf("SSH Docker Simulator temp dir: %s", tempDir)

	// Generate SSH key pair
	s.PrivateKeyPath = filepath.Join(tempDir, "id_ed25519")
	s.PublicKeyPath = filepath.Join(tempDir, "id_ed25519.pub")
	err = GenerateSSHKeyPair(s.PrivateKeyPath, s.PublicKeyPath)
	if err != nil {
		os.RemoveAll(tempDir)
		return fmt.Errorf("failed to generate SSH key pair: %w", err)
	}

	// Read public key for container configuration
	publicKeyBytes, err := os.ReadFile(s.PublicKeyPath)
	if err != nil {
		os.RemoveAll(tempDir)
		return fmt.Errorf("failed to read public key: %w", err)
	}
	publicKeyContent := string(publicKeyBytes)

	// Create containers in parallel
	if err := s.createContainers(t, publicKeyContent); err != nil {
		os.RemoveAll(tempDir)
		return fmt.Errorf("failed to create containers: %w", err)
	}

	// Configure known_hosts for host key verification
	if err := s.configureKnownHosts(t); err != nil {
		os.RemoveAll(tempDir)
		return fmt.Errorf("failed to configure known_hosts: %w", err)
	}

	// Register cleanup
	t.Cleanup(func() {
		s.cleanup(t)
	})

	s.started = true

	t.Logf("SSH Docker Simulator started successfully")
	for name, container := range s.containers {
		t.Logf("  %s: %s (IP: %s)", name, container.Address, container.ContainerIP)
	}

	return nil
}

// SSHTarget returns the target address and SSH module configuration for the named container.
// For direct connections, returns the external address. For jumpbox setups, returns the internal address.
func (s *SSHDockerSimulator) SSHTarget(containerName string) (address string, config string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.started {
		return "", "", fmt.Errorf("simulator not started")
	}

	target := s.containers[containerName]
	if target == nil {
		return "", "", fmt.Errorf("container %q not found", containerName)
	}

	// Determine address based on whether we're using a jumpbox
	if s.jumpboxName != "" {
		// For jumpbox, use internal IP:22
		address = fmt.Sprintf("%s:22", target.ContainerIP)
	} else {
		// For direct, use external address
		address = target.Address
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "user = \"%s\"\n", s.Username)
	fmt.Fprintf(&sb, "password = \"%s\"\n", s.Password)
	sb.WriteString("allow_insecure_host_key = true\n")
	fmt.Fprintf(&sb, "default_port = \"%s\"\n", target.MappedPort.Port())
	sb.WriteString("connect_timeout = \"30s\"\n")

	// Add jumpbox configuration if enabled
	if s.jumpboxName != "" {
		if jumpbox := s.containers[s.jumpboxName]; jumpbox != nil {
			fmt.Fprintf(&sb, "jumpbox = \"%s\"\n", jumpbox.Address)
		}
	}

	// Add group configuration for ssh.bash tests
	if s.GroupName != "" {
		fmt.Fprintf(&sb, "group_name = \"%s\"\n", s.GroupName)
	}

	// Add execution management directory for ssh.bash
	sb.WriteString("execution_management_directory = \"/tmp/maestro-ssh\"\n")

	return address, sb.String(), nil
}

// GetContainerAddress returns the container's external address (host:port).
func (s *SSHDockerSimulator) GetContainerAddress(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if container := s.containers[name]; container != nil {
		return container.Address
	}
	return ""
}

// GetContainerIP returns the container's internal IP for jumpbox scenarios.
func (s *SSHDockerSimulator) GetContainerIP(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if container := s.containers[name]; container != nil {
		return container.ContainerIP
	}
	return ""
}

// GetContainer returns the named container.
func (s *SSHDockerSimulator) GetContainer(name string) *SSHContainer {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.containers[name]
}

// cleanup terminates all containers and removes temporary files.
func (s *SSHDockerSimulator) cleanup(t *testing.T) {
	s.mu.Lock()
	defer s.mu.Unlock()

	ctx := context.Background()

	// Terminate all containers
	for name, container := range s.containers {
		if container != nil && container.Container != nil {
			t.Logf("Terminating SSH container %s", name)
			if err := container.Container.Terminate(ctx); err != nil {
				t.Logf("Failed to terminate container %s: %v", name, err)
			}
		}
	}

	// Remove temporary directory
	if s.tempDir != "" {
		t.Logf("Removing temp dir: %s", s.tempDir)
		if err := os.RemoveAll(s.tempDir); err != nil {
			t.Logf("Failed to remove temp dir: %v", err)
		}
	}
}

// createContainers creates all SSH containers specified in containerNames.
func (s *SSHDockerSimulator) createContainers(t *testing.T, publicKey string) error {
	ctx := t.Context()

	type containerResult struct {
		name      string
		container *SSHContainer
		err       error
	}

	// Channel to collect results from parallel container creation
	resultsCh := make(chan containerResult, len(s.containerNames))

	// Create all containers in parallel for speed
	for _, name := range s.containerNames {
		go func(n string) {
			container, err := s.createSSHContainer(ctx, t, n, publicKey)
			resultsCh <- containerResult{n, container, err}
		}(name)
	}

	// Collect all results before checking errors
	// This ensures we store all successful containers for cleanup
	results := make([]containerResult, 0, len(s.containerNames))
	for i := 0; i < len(s.containerNames); i++ {
		results = append(results, <-resultsCh)
	}

	// Store all successful containers first (for cleanup on error)
	var firstErr error
	for _, result := range results {
		if result.err != nil && firstErr == nil {
			firstErr = result.err
		}
		if result.container != nil {
			s.containers[result.name] = result.container
		}
	}

	// Return first error if any
	if firstErr != nil {
		return firstErr
	}

	return nil
}

// createSSHContainer creates a single SSH-enabled container.
func (s *SSHDockerSimulator) createSSHContainer(ctx context.Context, t *testing.T, name, publicKey string) (*SSHContainer, error) {
	// Create SSH server initialization script
	initScript := s.buildContainerInitScript(publicKey)

	// Create container request
	sshPort, _ := network.ParsePort("22/tcp")

	req := testcontainers.ContainerRequest{
		Image:        "ssh_server:noble", // Pre-built image with openssh-server, sudo, and login
		ExposedPorts: []string{sshPort.String()},
		Cmd:          []string{"/bin/bash", "-c", initScript},
		WaitingFor:   wait.ForListeningPort(sshPort.String()).WithStartupTimeout(180 * time.Second),
	}

	// Start container
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to start %s container: %w", name, err)
	}

	// Get container details
	host, err := container.Host(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get %s container host: %w", name, err)
	}

	mappedPort, err := container.MappedPort(ctx, sshPort.String())
	if err != nil {
		return nil, fmt.Errorf("failed to get %s container mapped port: %w", name, err)
	}

	// Get container IP for internal communication
	containerIP, err := container.ContainerIP(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get %s container IP: %w", name, err)
	}

	address := fmt.Sprintf("%s:%s", host, mappedPort.Port())

	sshContainer := &SSHContainer{
		Container:   container,
		SSHPort:     sshPort,
		Host:        host,
		MappedPort:  mappedPort,
		Address:     address,
		ContainerIP: containerIP,
		Username:    s.Username,
		Password:    s.Password,
	}

	t.Logf("Created %s SSH container: %s (IP: %s)", name, address, containerIP)

	// Test basic connectivity
	if err := s.testSSHConnectivity(ctx, t, sshContainer); err != nil {
		t.Logf("Warning: SSH connectivity test failed for %s (may be transient): %v", name, err)
	} else {
		t.Logf("SSH connectivity verified for %s container", name)
	}

	return sshContainer, nil
}

// buildContainerInitScript creates the initialization script for SSH containers.
// Packages (openssh-server, sudo, login) are pre-installed in the base image.
func (s *SSHDockerSimulator) buildContainerInitScript(publicKey string) string {
	return fmt.Sprintf(`#!/bin/bash
set -e

# Create sshd user for privilege separation (normally done by openssh-server postinst)
useradd -r -s /usr/sbin/nologin -d /run/sshd sshd || true

# Generate host keys (normally done by openssh-server postinst)
ssh-keygen -A

# Create group for maestro operations
groupadd %s || true

# Create test user and add to group
useradd -m -s /bin/bash %s
echo '%s:%s' | chpasswd
usermod -a -G %s %s

# Set up SSH directory and authorized_keys
mkdir -p /home/%s/.ssh
echo '%s' > /home/%s/.ssh/authorized_keys
chown -R %s:%s /home/%s/.ssh
chmod 700 /home/%s/.ssh
chmod 600 /home/%s/.ssh/authorized_keys

# Configure SSH server
mkdir -p /var/run/sshd
echo 'PasswordAuthentication yes' >> /etc/ssh/sshd_config
echo 'PubkeyAuthentication yes' >> /etc/ssh/sshd_config
echo 'PermitRootLogin no' >> /etc/ssh/sshd_config
echo 'LogLevel VERBOSE' >> /etc/ssh/sshd_config
echo 'Subsystem sftp /usr/lib/openssh/sftp-server' >> /etc/ssh/sshd_config

# Custom initialization script (if provided)
%s

# Start SSH daemon
exec /usr/sbin/sshd -D -e
`,
		s.GroupName,
		s.Username, s.Username, s.Password,
		s.GroupName, s.Username,
		s.Username, publicKey, s.Username,
		s.Username, s.Username, s.Username,
		s.Username, s.Username,
		s.customInitScript,
	)
}

// testSSHConnectivity verifies basic SSH connectivity to a container.
func (s *SSHDockerSimulator) testSSHConnectivity(ctx context.Context, t *testing.T, container *SSHContainer) error {
	config := &ssh.ClientConfig{
		User: container.Username,
		Auth: []ssh.AuthMethod{
			ssh.Password(container.Password),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         10 * time.Second,
	}

	client, err := ssh.Dial("tcp", container.Address, config)
	if err != nil {
		return fmt.Errorf("failed to connect via SSH: %w", err)
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("failed to create SSH session: %w", err)
	}
	defer session.Close()

	output, err := session.Output("echo 'SSH connectivity test successful'")
	if err != nil {
		return fmt.Errorf("failed to execute test command: %w", err)
	}

	expectedOutput := "SSH connectivity test successful"
	if strings.TrimSpace(string(output)) != expectedOutput {
		return fmt.Errorf("unexpected output: got %q, expected %q", string(output), expectedOutput)
	}

	return nil
}
