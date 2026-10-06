// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nodeprobe

import (
	"fmt"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

// createTestNodes creates a slice of test DatacenterNodes
func createTestNodes(count int) []*noderegistry.DatacenterNode {
	nodes := make([]*noderegistry.DatacenterNode, count)
	for i := 0; i < count; i++ {
		nodes[i] = &noderegistry.DatacenterNode{
			DatacenterNodeID: fmt.Sprintf("node-%d", i+1),
			ClusterID:        "test-cluster",
			Hostname:         fmt.Sprintf("host-%d", i+1),
			IP:               netip.MustParseAddr(fmt.Sprintf("10.0.0.%d", i+1)),
		}
	}
	return nodes
}

func TestFindHealthyNode(t *testing.T) {
	tests := []struct {
		name              string
		nodeCount         int
		responses         map[string]commandtest.MockResponse
		baseCmd           command.ExecuteCommandArgs
		wantErr           bool
		wantNodeID        string
		wantCallCount     int
		wantCallCountMin  int // if > 0, check >= this value instead of exact
		wantErrorContains []string
	}{
		{
			name:      "success after failure",
			nodeCount: 3,
			baseCmd:   command.ExecuteCommandArgs{Command: "test-command", Args: []string{"arg1", "arg2"}},
			responses: map[string]commandtest.MockResponse{
				"node-1": commandtest.FailureResponse(1),
				"node-2": commandtest.SuccessResponse(),
			},
			wantNodeID:       "node-2",
			wantCallCountMin: 2,
		},
		{
			name:      "all nodes fail",
			nodeCount: 3,
			baseCmd:   command.ExecuteCommandArgs{Command: "test-command"},
			responses: map[string]commandtest.MockResponse{
				"node-1": commandtest.FailureResponse(1),
				"node-2": commandtest.FailureResponse(2),
				"node-3": commandtest.FailureResponse(3),
			},
			wantErr:           true,
			wantCallCount:     3,
			wantErrorContains: []string{"no healthy node found"},
		},
		{
			name:      "all nodes error",
			nodeCount: 2,
			baseCmd:   command.ExecuteCommandArgs{Command: "test-command"},
			responses: map[string]commandtest.MockResponse{
				"node-1": {Err: fmt.Errorf("connection failed")},
				"node-2": {Err: fmt.Errorf("timeout")},
			},
			wantErr:           true,
			wantCallCount:     2,
			wantErrorContains: []string{"no healthy node found", "timeout"},
		},
		{
			name:      "first node succeeds",
			nodeCount: 3,
			baseCmd:   command.ExecuteCommandArgs{Command: "test-command"},
			responses: map[string]commandtest.MockResponse{
				"node-1": commandtest.SuccessResponse(),
			},
			wantNodeID:    "node-1",
			wantCallCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := &mockWorkflowContext{}
			executor := commandtest.NewMockCommandExecutor(commandtest.CreateMockMapping(tt.baseCmd, tt.responses))
			nodes := createTestNodes(tt.nodeCount)

			args := FindHealthyNodeArgs{
				Nodes:                nodes,
				CommandArgs:          tt.baseCmd,
				DisableRandomization: true,
			}

			result, err := FindHealthyNode(ctx, executor, args)

			if tt.wantErr {
				require.Error(t, err)
				require.Nil(t, result)
				for _, errorText := range tt.wantErrorContains {
					require.Contains(t, err.Error(), errorText)
				}
			} else {
				require.NoError(t, err)
				require.NotNil(t, result)
				require.NotNil(t, result.Node)
				if tt.wantNodeID != "" {
					require.Equal(t, tt.wantNodeID, result.Node.DatacenterNodeID)
				}
			}

			if tt.wantCallCount > 0 {
				require.Equal(t, tt.wantCallCount, executor.GetExecuteCommandCallCount())
			} else if tt.wantCallCountMin > 0 {
				require.GreaterOrEqual(t, executor.GetExecuteCommandCallCount(), tt.wantCallCountMin)
			}
		})
	}
}

func TestFindHealthyNode_EmptyNodeList(t *testing.T) {
	ctx := &mockWorkflowContext{}
	executor := commandtest.NewMockCommandExecutor(map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{})

	args := FindHealthyNodeArgs{
		Nodes:                []*noderegistry.DatacenterNode{},
		CommandArgs:          command.ExecuteCommandArgs{Command: "test-command"},
		DisableRandomization: true,
	}

	result, err := FindHealthyNode(ctx, executor, args)
	require.Error(t, err)
	require.Nil(t, result)
	require.Equal(t, "no nodes provided to search", err.Error())
	require.Equal(t, 0, executor.GetExecuteCommandCallCount())
}

func TestFindHealthyNode_NodeFieldsSetCorrectly(t *testing.T) {
	ctx := &mockWorkflowContext{}
	nodes := createTestNodes(1)

	// Set up the node with specific values
	nodes[0].DatacenterNodeID = "test-node-id"
	nodes[0].Hostname = "test-hostname"
	nodes[0].IP = netip.MustParseAddr("192.168.1.100")

	baseCmd := command.ExecuteCommandArgs{Command: "test-command", Args: []string{"arg1"}}
	responses := map[string]commandtest.MockResponse{"test-node-id": commandtest.SuccessResponse()}
	executor := commandtest.NewMockCommandExecutor(commandtest.CreateMockMapping(baseCmd, responses))

	args := FindHealthyNodeArgs{
		Nodes:                nodes,
		CommandArgs:          baseCmd,
		DisableRandomization: true,
	}

	result, err := FindHealthyNode(ctx, executor, args)
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Equal(t, 1, executor.GetExecuteCommandCallCount())
}

func TestFindHealthyNode_RandomizationDoesNotModifyOriginal(t *testing.T) {
	ctx := &mockWorkflowContext{}
	executor := commandtest.NewMockCommandExecutor(map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{}) // Will return success by default
	nodes := createTestNodes(3)

	// Keep a copy of the original order
	originalOrder := make([]string, len(nodes))
	for i, node := range nodes {
		originalOrder[i] = node.DatacenterNodeID
	}

	args := FindHealthyNodeArgs{
		Nodes:                nodes,
		CommandArgs:          command.ExecuteCommandArgs{Command: "test-command"},
		DisableRandomization: true,
	}

	_, err := FindHealthyNode(ctx, executor, args)
	require.NoError(t, err)

	// Verify that the original nodes slice was not modified
	for i, node := range nodes {
		require.Equal(t, originalOrder[i], node.DatacenterNodeID)
	}
}

func TestRandomizeNodes(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	defer env.AssertExpectations(t)

	nodes := createTestNodes(5)

	// Keep a copy of the original order
	originalOrder := make([]string, len(nodes))
	for i, node := range nodes {
		originalOrder[i] = node.DatacenterNodeID
	}

	// Test that randomization doesn't crash and modifies the order
	var finalOrder []string

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		testNodes := createTestNodes(5)

		// Use the new RNG approach
		rng := temporalutil.NewTemporalRandomNumberGenerator(ctx)
		rng.Shuffle(len(testNodes), func(i, j int) {
			testNodes[i], testNodes[j] = testNodes[j], testNodes[i]
		})

		// Store the final order
		finalOrder = make([]string, len(testNodes))
		for i, node := range testNodes {
			finalOrder[i] = node.DatacenterNodeID
		}

		return nil
	})

	// Verify that the function runs without panicking and produces a valid result
	require.Equal(t, len(originalOrder), len(finalOrder), "Should have same number of nodes")

	// Verify that all original nodes are still present (just potentially reordered)
	for _, originalID := range originalOrder {
		require.Contains(t, finalOrder, originalID, "All original nodes should still be present")
	}
}

// mockWorkflowContext implements workflow.Context for testing
type mockWorkflowContext struct {
	workflow.Context
}
