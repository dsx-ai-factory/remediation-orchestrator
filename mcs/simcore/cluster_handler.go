// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package simcore

import "github.com/dsx-ai-factory/remediation-orchestrator/mcs"

// ControlNode is the target the Slurm control node's commands arrive under.
const ControlNode = "mcs-scontrol"

// ClusterCommandHandler resolves bridge commands against an MCS cluster.
type ClusterCommandHandler struct {
	cluster *mcs.ClusterState
}

// NewClusterCommandHandler returns a handler that runs commands on cluster.
func NewClusterCommandHandler(cluster *mcs.ClusterState) *ClusterCommandHandler {
	return &ClusterCommandHandler{cluster: cluster}
}

// HandleCommand runs command on the node whose ID or serial is nodeID. The
// bridge's default targets and the Slurm control node run on the first node as
// control commands.
func (h *ClusterCommandHandler) HandleCommand(nodeID, command string) *CommandResult {
	control := isDefaultBridgeNode(nodeID)
	if control {
		if fallbackNodeID, ok := h.cluster.FirstNodeID(); ok {
			nodeID = fallbackNodeID
		}
	} else if resolvedNodeID, ok := h.cluster.ResolveNodeID(nodeID); ok {
		nodeID = resolvedNodeID
	}
	event := mcs.ClassifySSHCommand(nodeID, command)
	event.Control = control
	response, err := h.cluster.ResolveEvent(event)
	if err != nil {
		return &CommandResult{Stderr: err.Error() + "\n", ExitCode: 1}
	}
	return &CommandResult{
		Stdout:   response.Stdout,
		Stderr:   response.Stderr,
		ExitCode: response.ExitCode,
	}
}

func isDefaultBridgeNode(nodeID string) bool {
	return nodeID == "" || nodeID == defaultTargetNode || nodeID == unknownTargetNode || nodeID == ControlNode
}
