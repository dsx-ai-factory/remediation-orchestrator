// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package simcore

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// ControlNode is the target the Slurm control node's commands arrive under.
const ControlNode = mcs.ControlNodeName

// ClusterCommandHandler resolves bridge commands against an MCS cluster.
type ClusterCommandHandler struct {
	cluster *mcs.ClusterState
}

// RendererSelector limits snapshot copying to the renderer needed by an executed
// simple command. It receives the command's argv joined by spaces, with a word
// that holds whitespace or a quote double quoted after any name=. A nil renderer uses the normal Go path without a snapshot; nil node IDs include
// all nodes, while an empty slice includes only the command node through
// RenderContext.Node.
type RendererSelector func(command string) (mcs.RendererFunc, []string)

// NewClusterCommandHandler returns a handler that runs commands on cluster.
func NewClusterCommandHandler(cluster *mcs.ClusterState) *ClusterCommandHandler {
	return &ClusterCommandHandler{cluster: cluster}
}

// HandleCommand runs command on the node whose ID or serial is nodeID, the way
// bash -c would, as the bridge's default user. The bridge's default targets
// and the Slurm control node run on the first node as control commands.
func (h *ClusterCommandHandler) HandleCommand(nodeID, command string) *CommandResult {
	return h.HandleShellCommand(nodeID, command, nil, nil)
}

// HandleCommandWithEnvironment runs command with env, the NAME=VALUE pairs of
// the shell's environment.
func (h *ClusterCommandHandler) HandleCommandWithEnvironment(nodeID, command string, env []string) *CommandResult {
	return h.HandleShellCommand(nodeID, command, env, nil)
}

// HandleCommandWithRendererSelector runs command as the bridge's default user
// with selector; see HandleShellCommand.
func (h *ClusterCommandHandler) HandleCommandWithRendererSelector(nodeID, command string, selector RendererSelector) *CommandResult {
	return h.HandleShellCommand(nodeID, command, nil, selector)
}

// HandleShellCommand runs command with env, or as the bridge's default user
// when env is nil, choosing a snapshot scope with selector before each simple
// command's effects so unrelated commands cannot expand its snapshot. Custom
// renderers see completed effects; declining one never repeats them.
func (h *ClusterCommandHandler) HandleShellCommand(nodeID, command string, env []string, selector RendererSelector) *CommandResult {
	if env == nil {
		env = shellEnvironment(defaultBridgeUser, nil)
	}
	return h.runShell(nodeID, command, env, selector)
}

// handleSingle runs one simple command, the commandText of the argv bash
// would run, as one cluster event.
func (h *ClusterCommandHandler) handleSingle(nodeID, command string, selector RendererSelector) *CommandResult {
	var renderer mcs.RendererFunc
	var snapshotNodeIDs []string
	if selector != nil {
		renderer, snapshotNodeIDs = selector(command)
	}
	return h.handleSingleWithRenderer(nodeID, command, renderer, snapshotNodeIDs...)
}

func (h *ClusterCommandHandler) handleSingleWithRenderer(nodeID, command string, renderer mcs.RendererFunc, snapshotNodeIDs ...string) *CommandResult {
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
	response, err := h.cluster.ResolveEventWithRenderer(event, renderer, snapshotNodeIDs...)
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
