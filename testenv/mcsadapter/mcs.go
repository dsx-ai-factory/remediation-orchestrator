// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package mcsadapter provides Starlark module mocks that route calls into
// MCS's state engine, so tests can run workflows against a stateful simulated
// cluster instead of hardcoded mock responses.
//
// Each adapter replaces an existing mock module (BCM, Slurm, domains).
// The workflow's Starlark calls hit MCS, which evaluates scenario actions and
// returns state-driven results. This means a single workflow run actually
// exercises script logic that depends on causal state changes.
//
// These are TEST-ONLY adapters. The standalone simulator's network surface
// (e.g., SSHBridge) is a separate concern.
package mcsadapter

import (
	"fmt"
	"log/slog"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
)

// BCM returns a typed BCM module backed by MCS. Specifically,
// bcm.reset_node(hostname) is routed through MCS by sending the command
// "nvidia-smi -r" to the node, which triggers any matching gpu_reset scenario
// action and (on success) clears GPU faults from MCS state.
//
// providerName is the BCM provider identifier (e.g., "prod", "primary"); the
// module registers as bcm_<providerName>.
func BCM(logger *slog.Logger, providerName string, cluster *mcs.ClusterState) scriptrt.Module {
	dict := scriptrt.StarDict{
		"reset_node": scriptrt.MakeStarFn(
			"Reset a node via MCS-backed BCM simulator.",
			[]scriptrt.Param{
				{Name: "node", Doc: "The name of the node to reset."},
				{Name: "fail_on_lost_node", Doc: "Whether to fail if the node does not come back.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "result", Doc: "Reset result with .success field."},
			},
			func(ctx workflow.Context, node string, failOnLostNode bool) (*bcm.ResetNodeResult, error) {
				before, ok := cluster.GetNode(node)
				if !ok {
					return nil, fmt.Errorf("MCS BCM reset_node node %q not found", node)
				}

				resp, err := cluster.ResolveCommand(node, "nvidia-smi -r")
				if err != nil {
					logger.Debug(fmt.Sprintf("MCS BCM reset_node error: node=%s err=%v", node, err))
					return &bcm.ResetNodeResult{Success: false}, nil
				}
				if resp.ExitCode != 0 {
					return &bcm.ResetNodeResult{Success: false}, nil
				}
				if len(before.Faults) > 0 && !resp.Action.Matched {
					return nil, fmt.Errorf("MCS BCM reset_node node %q had faults but did not match a repair action", node)
				}
				// A power-cycle brings a powered-off node back up, out-of-band
				// from the SSH path above. PowerOnNode is idempotent for nodes
				// that were already up.
				if err := cluster.PowerOnNode(node); err != nil {
					return nil, fmt.Errorf("MCS BCM reset_node power-on %q: %w", node, err)
				}
				// BCM reset always reports success when the power-cycle completes;
				// whether the underlying GPU fault was actually cleared is up to the
				// scenario's gpu_reset action and is observed by downstream
				// validation (screentest, healthcheck).
				logger.Debug(fmt.Sprintf("MCS BCM reset_node: node=%s action=%q matched=%v succeeded=%v",
					node, resp.Action.Name, resp.Action.Matched, resp.Action.Succeeded))
				return &bcm.ResetNodeResult{Success: true}, nil
			},
		),
		"get_node_status": scriptrt.MakeStarFn(
			"Get a node's BCM status via the MCS-backed BCM simulator.",
			[]scriptrt.Param{
				{Name: "node", Doc: "The name of the node to get the status of."},
			},
			[]scriptrt.Return{
				{Name: "status", Doc: "The node's BCM status."},
			},
			func(ctx workflow.Context, node string) (*bcm.NodeStatus, error) {
				simNode, ok := cluster.GetNode(node)
				if !ok {
					return nil, fmt.Errorf("MCS BCM get_node_status node %q not found", node)
				}
				// BCM power is out-of-band: a powered-off node reports DOWN
				// regardless of SSH/health, and reset_node's power-cycle brings
				// it back up. GPU/healthcheck faults are a separate axis driven
				// through commands and screentest, not BCM power.
				status := "UP"
				if simNode.PoweredOff {
					status = "DOWN"
				}
				logger.Debug(fmt.Sprintf("MCS BCM get_node_status: node=%s status=%s", node, status))
				return &bcm.NodeStatus{NodeID: node, Status: status}, nil
			},
		),
		// _power_reset routes to SEND_TO_ENGINEER ("Node not found in OCI") when
		// oci_node.instance_id is empty, so a simulated node must report a
		// non-empty OCID. MCS has no OCI identity model, so the hostname doubles
		// as both the node name and a stand-in instance OCID.
		"get_oci_node": scriptrt.MakeStarFn(
			"Get a node's OCI cloud metadata via the MCS-backed BCM simulator.",
			[]scriptrt.Param{
				{Name: "node", Doc: "The name of the node."},
			},
			[]scriptrt.Return{
				{Name: "oci_node", Doc: "The OCI cloud node."},
			},
			func(ctx workflow.Context, node string) (*bcm.OciCloudNode, error) {
				if _, ok := cluster.GetNode(node); !ok {
					return nil, fmt.Errorf("MCS BCM get_oci_node node %q not found", node)
				}
				return &bcm.OciCloudNode{Node: node, InstanceOCID: node}, nil
			},
		),
	}
	return testenv.NewMockModule(
		"bcm_"+providerName,
		dict,
		scriptrt.MakeStarType("A BCM reset node result.", &bcm.ResetNodeResult{}),
		scriptrt.MakeStarType("A BCM node status.", &bcm.NodeStatus{}),
		scriptrt.MakeStarType("A BCM Cloud Node object backed by OCI resources.", &bcm.OciCloudNode{}),
	)
}
