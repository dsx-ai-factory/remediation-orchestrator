// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gravitational/teleport/api/types"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"golang.org/x/crypto/ssh"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/sshdockersim"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func TestUseTeleportPreference(t *testing.T) {
	tests := []struct {
		name          string
		configured    *bool
		featureFlagOn bool
		want          bool
	}{
		{name: "configured true overrides disabled flag", configured: boolPointer(true), want: true},
		{name: "configured false overrides enabled flag", configured: boolPointer(false), featureFlagOn: true, want: false},
		{name: "unset falls back to enabled flag", featureFlagOn: true, want: true},
		{name: "unset falls back to disabled flag", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			module := &Module{
				config: &ModuleConfig{UseTeleport: test.configured},
			}
			if test.configured == nil {
				module.featureFlags = featureflags.NewMockFeatureFlags(map[string]bool{
					FeatureFlagSSHUseTeleport: test.featureFlagOn,
				})
			}

			global, err := module.useTeleportGlobally(t.Context())
			if err != nil {
				t.Fatalf("useTeleportGlobally() error = %v", err)
			}
			if global != test.want {
				t.Errorf("useTeleportGlobally() = %t, want %t", global, test.want)
			}

			var workflowValue bool
			environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			environment.ExecuteWorkflow(func(ctx workflow.Context) error {
				var workflowErr error
				workflowValue, workflowErr = module.useTeleport(ctx)
				return workflowErr
			})
			if err := environment.GetWorkflowError(); err != nil {
				t.Fatalf("useTeleport() error = %v", err)
			}
			if workflowValue != test.want {
				t.Errorf("useTeleport() = %t, want %t", workflowValue, test.want)
			}
		})
	}
}

func TestTeleportDirectAndTunnelPreference(t *testing.T) {
	tests := []struct {
		name       string
		configured *bool
		flagOn     bool
		want       bool
	}{
		{name: "configured true overrides disabled flag", configured: boolPointer(true), want: true},
		{name: "configured false overrides enabled flag", configured: boolPointer(false), flagOn: true, want: false},
		{name: "unset falls back to enabled flag", flagOn: true, want: true},
		{name: "unset falls back to disabled flag", want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			module := &Module{
				config: &ModuleConfig{UseTeleportDirect: test.configured, TunnelUseTeleport: test.configured},
				featureFlags: featureflags.NewMockFeatureFlags(map[string]bool{
					FeatureFlagSSHUseTeleportDirect: test.flagOn,
					FeatureFlagSSHTunnelUseTeleport: test.flagOn,
				}),
			}

			direct, err := module.useTeleportDirectGlobally(t.Context())
			if err != nil {
				t.Fatalf("useTeleportDirectGlobally() error = %v", err)
			}
			if direct != test.want {
				t.Errorf("useTeleportDirectGlobally() = %t, want %t", direct, test.want)
			}

			tunnel, err := module.tunnelUseTeleportGlobally(t.Context())
			if err != nil {
				t.Fatalf("tunnelUseTeleportGlobally() error = %v", err)
			}
			if tunnel != test.want {
				t.Errorf("tunnelUseTeleportGlobally() = %t, want %t", tunnel, test.want)
			}

			var workflowValue bool
			environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			environment.ExecuteWorkflow(func(ctx workflow.Context) error {
				var workflowErr error
				workflowValue, workflowErr = module.useTeleportDirect(ctx)
				return workflowErr
			})
			if err := environment.GetWorkflowError(); err != nil {
				t.Fatalf("useTeleportDirect() error = %v", err)
			}
			if workflowValue != test.want {
				t.Errorf("useTeleportDirect() = %t, want %t", workflowValue, test.want)
			}
		})
	}
}

func TestPrioritizeHostAddresses(t *testing.T) {
	tests := []struct {
		name          string
		node          *noderegistry.DatacenterNode
		hostname      string
		ip            netip.Addr
		useTeleport   bool
		expected      string
		expectError   bool
		errorContains string
	}{
		{
			name: "Datacenter node IP takes highest priority",
			node: &noderegistry.DatacenterNode{
				DatacenterNodeID: "node1",
				IP:               netip.MustParseAddr("10.0.0.50"),
				Hostname:         "registry-host.example.com",
			},
			hostname:    "host1.example.com",
			ip:          netip.MustParseAddr("192.168.1.100"),
			useTeleport: false,
			expected:    "10.0.0.50",
		},
		{
			name: "Datacenter node hostname used when node has no IP",
			node: &noderegistry.DatacenterNode{
				DatacenterNodeID: "node1",
				IP:               netip.Addr{}, // No IP in registry
				Hostname:         "registry-host.example.com",
			},
			hostname:    "host1.example.com",
			ip:          netip.MustParseAddr("192.168.1.100"),
			useTeleport: false,
			expected:    "registry-host.example.com",
		},
		{
			name:        "Provided IP used when no datacenter node",
			node:        nil,
			hostname:    "host1.example.com",
			ip:          netip.MustParseAddr("192.168.1.100"),
			useTeleport: false,
			expected:    "192.168.1.100",
		},
		{
			name:        "Provided hostname used when no datacenter node and no IP",
			node:        nil,
			hostname:    "host1.example.com",
			ip:          netip.Addr{}, // Invalid IP
			useTeleport: false,
			expected:    "host1.example.com",
		},
		{
			name: "Provided IP used when datacenter node has no IP or hostname",
			node: &noderegistry.DatacenterNode{
				DatacenterNodeID: "node1",
				IP:               netip.Addr{}, // No IP in registry
				Hostname:         "",           // No hostname in registry
			},
			hostname: "host1.example.com",
			ip:       netip.MustParseAddr("192.168.1.100"),
			expected: "192.168.1.100",
		},
		{
			name: "Provided hostname used when datacenter node has no IP or hostname and no provided IP",
			node: &noderegistry.DatacenterNode{
				DatacenterNodeID: "node1",
				IP:               netip.Addr{}, // No IP in registry
				Hostname:         "",           // No hostname in registry
			},
			hostname:    "host1.example.com",
			ip:          netip.Addr{}, // Invalid IP
			useTeleport: false,
			expected:    "host1.example.com",
		},
		{
			name: "Error when no valid address found anywhere",
			node: &noderegistry.DatacenterNode{
				DatacenterNodeID: "node1",
				IP:               netip.Addr{}, // No IP in registry
				Hostname:         "",           // No hostname in registry
			},
			hostname:      "",
			ip:            netip.Addr{}, // Invalid IP
			useTeleport:   false,
			expectError:   true,
			errorContains: "no valid host address found",
		},
		{
			name:          "Error when no datacenter node and no valid addresses",
			node:          nil,
			hostname:      "",
			ip:            netip.Addr{}, // Invalid IP
			useTeleport:   false,
			expectError:   true,
			errorContains: "no valid host address found",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := prioritizeHostAddresses(tt.node, tt.hostname, tt.ip, tt.useTeleport)

			if tt.expectError {
				if err == nil {
					t.Errorf("Expected error containing %q, got no error", tt.errorContains)
				} else if tt.errorContains != "" && !strings.Contains(err.Error(), tt.errorContains) {
					t.Errorf("Expected error containing %q, got %q", tt.errorContains, err.Error())
				}
			} else {
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
				}
				if result != tt.expected {
					t.Errorf("Expected %q, got %q", tt.expected, result)
				}
			}
		})
	}
}

func TestTeleportJumpboxHostname(t *testing.T) {
	for _, tc := range []struct {
		name        string
		config      ModuleConfig
		skipJumpbox bool
		want        string
	}{
		{
			name: "Teleport jumpbox enables path without native jumpbox",
			config: ModuleConfig{
				Teleport: TeleportConfig{Jumpbox: "teleport-jumpbox"},
			},
			want: "teleport-jumpbox",
		},
		{
			name: "Teleport jumpbox overrides native jumpbox hostname",
			config: ModuleConfig{
				Jumpbox:  "native-jumpbox.example.com",
				Teleport: TeleportConfig{Jumpbox: "teleport-jumpbox"},
			},
			want: "teleport-jumpbox",
		},
		{
			name: "Native jumpbox short hostname is the fallback",
			config: ModuleConfig{
				Jumpbox: "native-jumpbox.example.com",
			},
			want: "native-jumpbox",
		},
		{
			name: "Skip flag disables configured Teleport jumpbox",
			config: ModuleConfig{
				Teleport: TeleportConfig{Jumpbox: "teleport-jumpbox"},
			},
			skipJumpbox: true,
			want:        "",
		},
		{
			name:   "No jumpbox configured",
			config: ModuleConfig{},
			want:   "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := teleportJumpboxHostname(tc.config, tc.skipJumpbox); got != tc.want {
				t.Errorf("teleportJumpboxHostname() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPinnedTeleportTarget(t *testing.T) {
	unreachable := errors.New("unable to locate node")
	for _, tc := range []struct {
		name, jumpbox, id string
		skip              bool
		wantDials         int
	}{
		{"missing ID", "", "", false, 0},
		{"blank ID", "", "  ", false, 0},
		{"skipped jumpbox", "gateway", "", true, 0},
		{"jumpbox needs no target ID", "gateway", "", false, 1},
		{"direct route stays selected", "gateway", "tp-control", true, 1},
		{"unreachable ID never retries by hostname", "", "tp-control", false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sa := &sshActivities{
				config: ModuleConfig{Teleport: TeleportConfig{Jumpbox: tc.jumpbox}},
				featureFlags: featureflags.NewMockFeatureFlags(map[string]bool{
					FeatureFlagSSHTeleportSkipJumpbox: tc.skip,
				}),
			}
			target := NodeTarget{Host: "management", UseTeleport: true, TeleportNodeID: tc.id}
			dials := 0
			dial := func(_ context.Context, _, host, id string, skip *bool) (*ssh.Client, func(), error) {
				dials++
				if host != target.Host || id != tc.id || skip == nil || *skip != tc.skip {
					t.Errorf("unexpected Teleport destination: host = %q, id = %q, skip = %v", host, id, skip)
				}
				return nil, nil, unreachable
			}
			_, _, err := sa.connectTarget(t.Context(), target, clientOptionsNameDefault, dial)
			if err == nil || dials != tc.wantDials || tc.wantDials == 1 && !errors.Is(err, unreachable) {
				t.Fatalf("dials = %d, want %d; error = %v", dials, tc.wantDials, err)
			}
		})
	}
}

func TestTunnelTargetWithPort(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
		port   int
		want   string
	}{
		{
			name:   "defaults to https port",
			target: "bcm.example.com",
			want:   "bcm.example.com:443",
		},
		{
			name:   "uses configured port",
			target: "bcm.example.com",
			port:   8081,
			want:   "bcm.example.com:8081",
		},
		{
			name:   "preserves target port",
			target: "bcm.example.com:8443",
			port:   8081,
			want:   "bcm.example.com:8443",
		},
		{
			name:   "normalizes bracketed ipv6 without port",
			target: "[2001:db8::1]",
			port:   8081,
			want:   "[2001:db8::1]:8081",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tunnelTargetWithPort(tc.target, tc.port); got != tc.want {
				t.Fatalf("tunnelTargetWithPort(%q, %d) = %q, want %q", tc.target, tc.port, got, tc.want)
			}
		})
	}
}

func TestIPAddressParsing(t *testing.T) {
	tests := []struct {
		name   string
		ip     string
		valid  bool
		isIPv6 bool
	}{
		{"Valid IPv4", "192.168.1.100", true, false},
		{"Valid IPv6", "2001:db8::1", true, true},
		{"IPv6 with zone", "fe80::1%eth0", true, true},
		{"Localhost IPv4", "127.0.0.1", true, false},
		{"Localhost IPv6", "::1", true, true},
		{"Invalid IP", "999.999.999.999", false, false},
		{"Empty string", "", false, false},
		{"Not an IP", "not-an-ip", false, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, err := netip.ParseAddr(tt.ip)
			if tt.valid {
				if err != nil {
					t.Errorf("Should parse valid IP %q, got error: %v", tt.ip, err)
				}
				if !addr.IsValid() {
					t.Errorf("Parsed IP %q should be valid", tt.ip)
				}
				if addr.Is6() != tt.isIPv6 {
					t.Errorf("IPv6 detection mismatch for %q: expected %v, got %v", tt.ip, tt.isIPv6, addr.Is6())
				}
				if addr.String() != tt.ip {
					t.Errorf("String representation mismatch for %q: expected %q, got %q", tt.ip, tt.ip, addr.String())
				}
			} else {
				if err == nil {
					t.Errorf("Should fail to parse invalid IP %q", tt.ip)
				}
				if addr.IsValid() {
					t.Errorf("Invalid IP %q should not be valid", tt.ip)
				}
			}
		})
	}
}

func TestIPPrioritizationLogic(t *testing.T) {
	tests := []struct {
		name         string
		nodeIP       string
		nodeHost     string
		providedIP   string
		providedHost string
		useTeleport  bool
		expected     string
		description  string
	}{
		{
			name:         "Datacenter node IP takes highest priority",
			nodeIP:       "10.0.0.50",
			nodeHost:     "node.example.com",
			providedIP:   "192.168.1.100",
			providedHost: "host.example.com",
			useTeleport:  false,
			expected:     "10.0.0.50",
			description:  "Datacenter node IP should override all other options",
		},
		{
			name:         "Datacenter node hostname takes second priority",
			nodeIP:       "",
			nodeHost:     "node.example.com",
			providedIP:   "192.168.1.100",
			providedHost: "host.example.com",
			useTeleport:  false,
			expected:     "node.example.com",
			description:  "When node has no IP, node hostname should override provided options",
		},
		{
			name:         "Provided IP takes third priority",
			nodeIP:       "",
			nodeHost:     "",
			providedIP:   "192.168.1.100",
			providedHost: "host.example.com",
			useTeleport:  false,
			expected:     "192.168.1.100",
			description:  "When node has no IP or hostname, provided IP should be used",
		},
		{
			name:         "Provided hostname takes lowest priority",
			nodeIP:       "",
			nodeHost:     "",
			providedIP:   "",
			providedHost: "host.example.com",
			useTeleport:  false,
			expected:     "host.example.com",
			description:  "When nothing else available, provided hostname should be used",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Build node if we have node data
			var node *noderegistry.DatacenterNode
			if tt.nodeIP != "" || tt.nodeHost != "" {
				node = &noderegistry.DatacenterNode{
					DatacenterNodeID: "test-node",
					Hostname:         tt.nodeHost,
				}
				if tt.nodeIP != "" {
					node.IP = netip.MustParseAddr(tt.nodeIP)
				}
			}

			// Parse provided IP if provided
			var providedIP netip.Addr
			if tt.providedIP != "" {
				providedIP = netip.MustParseAddr(tt.providedIP)
			}

			// Test the prioritization logic
			result, err := prioritizeHostAddresses(node, tt.providedHost, providedIP, tt.useTeleport)
			if err != nil {
				t.Errorf("Unexpected error: %v", err)
			}

			if result != tt.expected {
				t.Errorf("%s: expected %q, got %q", tt.description, tt.expected, result)
			}
		})
	}
}

// TestSSHHandshakeTimeoutWithJumpbox tests the jumpbox path timeout handling
// using the sshdockersim to create a real jumpbox setup
func TestSSHHandshakeTimeoutWithJumpbox(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	t.Parallel()

	// Create simulator with jumpbox setup
	sim, err := sshdockersim.NewSSHDockerSimulator(
		sshdockersim.WithSimpleJumpboxSetup(),
		sshdockersim.WithUsername("testuser"),
		sshdockersim.WithGroupName("testgroup"),
	)
	if err != nil {
		t.Fatalf("Failed to create SSH simulator: %v", err)
	}
	err = sim.Start(t)
	if err != nil {
		t.Fatalf("Failed to start SSH simulator: %v", err)
	}

	// Get jumpbox address
	jumpboxAddr := sim.GetContainerAddress("jumpbox")
	t.Logf("Jumpbox address: %s", jumpboxAddr)

	// Connect to jumpbox
	jumpboxConfig := &ssh.ClientConfig{
		User:            sim.Username,
		Auth:            []ssh.AuthMethod{ssh.Password(sim.Password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}

	jumpboxClient, err := ssh.Dial("tcp", jumpboxAddr, jumpboxConfig)
	if err != nil {
		t.Fatalf("Failed to connect to jumpbox: %v", err)
	}
	defer jumpboxClient.Close()

	// Get target internal address for jumpbox routing
	// When connecting through a jumpbox, we need the container's internal IP:22,
	// not the external port-mapped address (which the jumpbox container cannot reach)
	targetInternalAddr := sim.GetContainerIP("target") + ":22"
	t.Logf("Target internal address: %s", targetInternalAddr)

	// Dial target through jumpbox using the internal address
	conn, err := jumpboxClient.Dial("tcp", targetInternalAddr)
	if err != nil {
		t.Fatalf("Failed to dial target through jumpbox: %v", err)
	}

	// Create SSH connection to target with timeout
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	type sshConnResult struct {
		ncc   ssh.Conn
		chans <-chan ssh.NewChannel
		reqs  <-chan *ssh.Request
		err   error
	}
	sshConnCh := make(chan sshConnResult, 1)

	go func() {
		ncc, chans, reqs, connErr := ssh.NewClientConn(conn, targetInternalAddr, jumpboxConfig)
		sshConnCh <- sshConnResult{ncc: ncc, chans: chans, reqs: reqs, err: connErr}
	}()

	select {
	case result := <-sshConnCh:
		if result.err != nil {
			t.Logf("SSH handshake failed (expected in some cases): %v", result.err)
		} else {
			// Success - clean up
			result.ncc.Close()
			t.Log("SSH handshake succeeded")
		}
	case <-ctx.Done():
		// Timeout - close conn to unblock goroutine
		conn.Close()
		t.Log("SSH handshake timed out - connection closed to unblock goroutine")
	}
}

func makeTestNode(t *testing.T, name, hostname string, labels map[string]string, expiry time.Time) types.Server {
	t.Helper()
	node, err := types.NewServerWithLabels(name, types.KindNode, types.ServerSpecV2{Hostname: hostname}, labels)
	if err != nil {
		t.Fatalf("failed to create test node %s: %v", name, err)
	}
	node.SetExpiry(expiry)
	return node
}

func TestSelectNodeByHostname(t *testing.T) {
	now := time.Now()
	configuredLabels := map[string]string{"cluster": "test-cluster"}
	hostnameLabels := map[string]string{"cluster": "test-cluster", "hostname": "node-01"}
	configuredHostnameLabels := map[string]string{"cluster": "test-cluster", "hostname": "configured-host"}

	tests := []struct {
		name             string
		targetHost       string
		configuredLabels map[string]string
		nodes            []types.Server
		wantName         string
		wantMatchCount   int
		wantErrContains  []string
	}{
		{
			name:       "hostname label takes precedence over real hostname",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "label-id", "other-host", hostnameLabels, now.Add(time.Minute)),
				makeTestNode(t, "hostname-id", "node-01", configuredLabels, now.Add(5*time.Minute)),
			},
			wantName:       "label-id",
			wantMatchCount: 1,
		},
		{
			name:       "latest hostname label registration wins",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "stale-label-id", "stale-host", hostnameLabels, now.Add(time.Minute)),
				makeTestNode(t, "fresh-label-id", "fresh-host", hostnameLabels, now.Add(5*time.Minute)),
			},
			wantName:       "fresh-label-id",
			wantMatchCount: 2,
		},
		{
			name:       "real hostname is used when the hostname label is absent",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "hostname-id", "node-01", configuredLabels, now.Add(time.Minute)),
			},
			wantName:       "hostname-id",
			wantMatchCount: 1,
		},
		{
			name:       "non-matching hostname label does not displace real hostname",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "other-label-id", "node-02", map[string]string{"cluster": "test-cluster", "hostname": "node-02"}, now.Add(5*time.Minute)),
				makeTestNode(t, "hostname-id", "node-01", configuredLabels, now.Add(time.Minute)),
			},
			wantName:       "hostname-id",
			wantMatchCount: 1,
		},
		{
			name:             "configured hostname label cannot replace target hostname",
			targetHost:       "requested-host",
			configuredLabels: configuredHostnameLabels,
			nodes: []types.Server{
				makeTestNode(t, "configured-id", "configured-host", configuredHostnameLabels, now.Add(5*time.Minute)),
				makeTestNode(t, "requested-id", "requested-host", configuredHostnameLabels, now.Add(time.Minute)),
			},
			wantName:       "requested-id",
			wantMatchCount: 1,
		},
		{
			name:             "no match keeps configured labels and target hostname separate",
			targetHost:       "requested-host",
			configuredLabels: configuredHostnameLabels,
			nodes: []types.Server{
				makeTestNode(t, "other-id", "other-host", configuredHostnameLabels, now.Add(time.Minute)),
			},
			wantErrContains: []string{
				"no nodes found matching labels:",
				"cluster:test-cluster",
				"hostname:configured-host",
				`target hostname: "requested-host"`,
			},
		},
		{
			name:       "configured labels still restrict real hostname matches",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "wrong-cluster-id", "node-01", map[string]string{"cluster": "other-cluster"}, now.Add(time.Minute)),
			},
			wantErrContains: []string{"no nodes found matching labels:", "cluster:test-cluster", `target hostname: "node-01"`},
		},
		{
			name:       "latest real hostname registration wins",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "fresh-hostname-id", "node-01", configuredLabels, now.Add(5*time.Minute)),
				makeTestNode(t, "stale-hostname-id", "node-01", configuredLabels, now.Add(time.Minute)),
			},
			wantName:       "fresh-hostname-id",
			wantMatchCount: 2,
		},
		{
			name:       "real hostname matching is case sensitive",
			targetHost: "node-01",
			nodes: []types.Server{
				makeTestNode(t, "case-id", "Node-01", configuredLabels, now.Add(time.Minute)),
			},
			wantErrContains: []string{"no nodes found matching labels:", "cluster:test-cluster", `target hostname: "node-01"`},
		},
		{
			name:       "missing hostname label does not match an empty target",
			targetHost: "",
			nodes: []types.Server{
				makeTestNode(t, "missing-label-id", "node-01", configuredLabels, now.Add(time.Minute)),
			},
			wantErrContains: []string{"no nodes found matching labels:", "cluster:test-cluster", `target hostname: ""`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			labels := configuredLabels
			if tt.configuredLabels != nil {
				labels = tt.configuredLabels
			}
			name, matchCount, err := selectNodeByHostname(tt.nodes, tt.targetHost, labels)

			if len(tt.wantErrContains) > 0 {
				if err == nil {
					t.Fatal("selectNodeByHostname() error = nil, want an error")
				}
				for _, want := range tt.wantErrContains {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error = %q, want it to contain %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("selectNodeByHostname() error = %v", err)
			}
			if name != tt.wantName {
				t.Errorf("name = %q, want %q", name, tt.wantName)
			}
			if matchCount != tt.wantMatchCount {
				t.Errorf("matchCount = %d, want %d", matchCount, tt.wantMatchCount)
			}
		})
	}
}
