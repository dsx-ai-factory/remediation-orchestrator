// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

type nodeCommandHandler func(n *mockNode, env map[string]string, stdout io.StringWriter, stderr io.StringWriter) (exitCode int, err error)

type mockNode struct {
	cluster      *mockCluster
	nodeID       NodeID
	hostname     NodeHostname
	offlineUntil time.Time
	cmdHandlers  map[string]nodeCommandHandler
}

type mockCluster struct {
	clusterID   ClusterID
	t           *testing.T
	env         *testsuite.TestWorkflowEnvironment
	nodes       map[NodeID]*mockNode
	hostnameMap map[string]NodeID // Map hostname to NodeID for deterministic lookup
	cmdHandlers map[string]nodeCommandHandler
}

func CreateMockCluster(t *testing.T, env *testsuite.TestWorkflowEnvironment) *mockCluster {
	return &mockCluster{
		t:           t,
		env:         env,
		nodes:       map[NodeID]*mockNode{},
		hostnameMap: map[string]NodeID{},
		cmdHandlers: map[string]nodeCommandHandler{},
		clusterID:   "test-cluster", // Set default cluster ID
	}
}

func (c *mockCluster) AddNode(nodeIdStr string, hostnameStr string) *mockNode {
	nodeID := NodeID(nodeIdStr)
	hostname := NodeHostname(hostnameStr)

	if _, ok := c.nodes[nodeID]; ok {
		c.t.Fatalf("node %s already exists", nodeID)
	}

	n := mockNode{
		cluster:      c,
		nodeID:       nodeID,
		hostname:     hostname,
		offlineUntil: time.Time{},
		cmdHandlers:  map[string]nodeCommandHandler{},
	}
	c.nodes[nodeID] = &n
	c.hostnameMap[hostnameStr] = nodeID

	return &n
}

func (c *mockCluster) AddCommandHandlerForAllNodes(command string, handler nodeCommandHandler) {
	if _, ok := c.cmdHandlers[command]; ok {
		c.t.Fatalf(`command "%s" already has a handler`, command)
	}
	c.cmdHandlers[command] = handler
}

func (n *mockNode) SetOfflineForDuration(offlineDuration time.Duration) {
	newOnlineTime := n.cluster.env.Now().Add(offlineDuration)
	n.offlineUntil = newOnlineTime
}

func (n *mockNode) IsOffline() bool {
	return n.offlineUntil.After(n.cluster.env.Now())
}

type basicCommandHandlerResult struct {
	exitCode int
	stdout   string
	stderr   string
}

func (n *mockNode) AddBasicCommandHandler(command string, result basicCommandHandlerResult) {
	n.AddCommandHandler(command,
		func(n *mockNode, env map[string]string, stdout io.StringWriter, stderr io.StringWriter) (exitCode int, err error) {
			stdout.WriteString(result.stdout)
			stderr.WriteString(result.stderr)
			return result.exitCode, nil
		})
}

func (n *mockNode) AddCommandHandler(command string, handler nodeCommandHandler) {
	if _, ok := n.cmdHandlers[command]; ok {
		n.cluster.t.Fatalf(`command "%s" already has a handler`, command)
	}
	n.cmdHandlers[command] = handler
}

func (c *mockCluster) BuildMockNodeRegistry() *noderegistry.MockNodeRegistry {
	nodes := []*noderegistry.DatacenterNode{}
	for nodeID, node := range c.nodes {
		nodes = append(nodes, &noderegistry.DatacenterNode{
			ClusterID:        string(node.cluster.clusterID),
			DatacenterNodeID: string(nodeID),
			Hostname:         string(node.hostname),
		})
	}
	return &noderegistry.MockNodeRegistry{
		Nodes: nodes,
	}
}

// Implement command.CommandExecutor
func (c *mockCluster) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	c.t.Logf("ExecuteCommand for node ID %s: %s %v", args.NodeID, args.Command, args.Args)

	// Find the node by NodeID or Hostname
	var n *mockNode
	var ok bool

	if args.NodeID != "" {
		n, ok = c.nodes[NodeID(args.NodeID)]
	} else if args.Hostname != "" {
		// Find node by hostname using deterministic lookup
		if nodeID, exists := c.hostnameMap[args.Hostname]; exists {
			n, ok = c.nodes[nodeID]
		}
	}

	// Debug logging
	if !ok {
		c.t.Logf("Node not found - NodeID: %s, Hostname: %s, Available nodes: %v", args.NodeID, args.Hostname, c.hostnameMap)
	}

	if !ok {
		if args.NodeID != "" {
			return nil, fmt.Errorf("mockNode %s not found", args.NodeID)
		} else {
			return nil, fmt.Errorf("mockNode with hostname %s not found", args.Hostname)
		}
	}

	// Check if node is offline
	if n.offlineUntil.After(c.env.Now()) {
		return nil, fmt.Errorf("mockNode %s is offline until %s", args.NodeID, n.offlineUntil)
	}

	// Execute the command
	commandStatement := strings.Join(append([]string{args.Command}, args.Args...), " ")
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	// First try to match a handler for the node specifically
	handler, ok := n.cmdHandlers[commandStatement]
	if ok {
		exitCode, err := handler(n, args.Environment, stdout, stderr)
		if err != nil {
			return nil, err
		}
		return &command.ExecuteCommandResult{
			ExitCode: exitCode,
			Stdout:   stdout.String(),
			Stderr:   stderr.String(),
		}, nil
	}

	// If no handler is found, try to match a handler for the cluster
	handler, ok = c.cmdHandlers[commandStatement]
	if ok {
		exitCode, err := handler(n, args.Environment, stdout, stderr)
		if err != nil {
			return nil, err
		}
		return &command.ExecuteCommandResult{
			ExitCode: exitCode,
			Stdout:   stdout.String(),
			Stderr:   stderr.String(),
		}, nil
	}

	// If no handler is found, return an error
	return nil, fmt.Errorf(`no handler found for command "%s" issued to node ID %s`, commandStatement, args.NodeID)
}

func (c *mockCluster) WaitForResponse(ctx workflow.Context, args command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	// For mock purposes, just try to execute a command and return reachable if it succeeds
	result, err := c.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  args.NodeID,
		Command: "echo",
		Args:    []string{"test"},
	})
	if err == nil && result.ExitCode == 0 {
		return &command.WaitForResponseResult{
			Reachable: true,
			Attempts:  1,
		}, nil
	}
	return &command.WaitForResponseResult{
		Reachable: false,
		Attempts:  1,
		LastError: "node not reachable",
	}, nil
}

func (c *mockCluster) WaitForSuccess(ctx workflow.Context, args command.WaitForSuccessArgs) (*command.WaitForSuccessResult, error) {
	result, err := c.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:   args.NodeID,
		Hostname: args.Hostname,
		IP:       args.IP,
		Command:  args.Command,
	})
	if err == nil && result.ExitCode == 0 {
		return &command.WaitForSuccessResult{
			Success:  true,
			Attempts: 1,
			Result:   result,
		}, nil
	}

	lastError := "command did not succeed"
	if err != nil {
		lastError = err.Error()
	} else {
		lastError = fmt.Sprintf("command exited with code %d", result.ExitCode)
	}
	return &command.WaitForSuccessResult{
		Success:   false,
		Attempts:  1,
		LastError: lastError,
	}, nil
}

var _ command.CommandExecutor = (*mockCluster)(nil)
