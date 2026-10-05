// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcsadapter

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/domains"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	mcsrender "github.com/dsx-ai-factory/remediation-orchestrator/mcs/render"
)

// Slurm supplies a Slurm module backed
// by MCS state. Slurm reads reflect ClusterState, and Slurm writes route through
// ResolveCommand so tests exercise the same command parser as simulator runs.
func Slurm(cluster *mcs.ClusterState) scriptrt.Module {
	dict := scriptrt.StarDict{
		"get_cluster_id": scriptrt.MakeStarFn(
			"Get the simulated Slurm scope identifier.",
			[]scriptrt.Param{},
			[]scriptrt.Return{
				{Name: "cluster_id", Doc: "The configured Slurm scope identifier."},
			},
			func(ctx workflow.Context) (string, error) {
				return cluster.ClusterID(), nil
			},
		),
		"get_domain_name": scriptrt.MakeStarFn(
			"Get the simulated topology domain for a node.",
			[]scriptrt.Param{
				{Name: "hostname", Doc: "The hostname to look up."},
			},
			[]scriptrt.Return{
				{Name: "name", Doc: "The node's domain name."},
			},
			func(t *starlark.Thread, hostname string) (string, error) {
				domain, ok := cluster.GetDomainName(hostname)
				if !ok {
					return "", fmt.Errorf("MCS Slurm get_domain_name: node %q has no domain", hostname)
				}
				return domain, nil
			},
		),
		"get_rack_name": scriptrt.MakeStarFn(
			"Get the simulated topology rack for a node.",
			[]scriptrt.Param{
				{Name: "hostname", Doc: "The hostname to look up."},
			},
			[]scriptrt.Return{
				{Name: "name", Doc: "The node's rack name."},
			},
			func(ctx workflow.Context, hostname string) (string, error) {
				rack, ok := cluster.GetRackName(hostname)
				if !ok {
					return "", fmt.Errorf("MCS Slurm get_rack_name: node %q has no rack", hostname)
				}
				return rack, nil
			},
		),
		"parse_drain_reason": scriptrt.MakeStarFn(
			"Parse a Slurm drain reason.",
			[]scriptrt.Param{
				{Name: "reason", Doc: "The drain reason string to parse."},
			},
			[]scriptrt.Return{
				{Name: "parsed_reason", Doc: "The parsed drain reason."},
			},
			func(ctx workflow.Context, reason string) (*slurm.ParsedDrainReason, error) {
				return slurm.ParseDrainReason(reason), nil
			},
		),
		"get_node_by_key": scriptrt.MakeStarFn(
			"Get a simulated Slurm node by key.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "node_id", Doc: "The node ID."},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting the node.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "node", Doc: "The node object."},
			},
			func(ctx workflow.Context, nodeID string, waitForSync bool) (*slurm.Node, error) {
				node, ok := cluster.GetNode(nodeID)
				if !ok {
					return nil, fmt.Errorf("MCS Slurm get_node_by_key: node %q not found", nodeID)
				}
				return SlurmNode(cluster.ClusterID(), node), nil
			},
		),
		"get_nodes": scriptrt.MakeStarFn(
			"Get simulated Slurm nodes by filters.",
			[]scriptrt.Param{
				{Name: "node_id_filter", Doc: "Filter by node ID.", Optional: true, Default: ""},
				{Name: "state_filter", Doc: "Filter by node state.", Optional: true, Default: ""},
				{Name: "reason_filter", Doc: "Filter by node reason.", Optional: true, Default: ""},
				{Name: "partition_filter", Doc: "Filter by partition.", Optional: true, Default: ""},
				{Name: "reservation_filter", Doc: "Filter by reservation.", Optional: true, Default: ""},
				{Name: "exact_node_ids_filter", Doc: "Filter by exact list of node IDs.", Optional: true, Default: []string{}},
				{Name: "exact_states_filter", Doc: "Filter by exact list of node states.", Optional: true, Default: []string{}},
				{Name: "exact_reasons_filter", Doc: "Filter by exact list of node reasons.", Optional: true, Default: []string{}},
				{Name: "exact_partitions_filter", Doc: "Filter by exact list of partitions.", Optional: true, Default: []string{}},
				{Name: "exact_reservations_filter", Doc: "Filter by exact list of reservations.", Optional: true, Default: []string{}},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting nodes.", Optional: true, Default: true},
				{Name: "updated_after_filter", Doc: "Only return nodes updated at or after this time.", Optional: true, Default: time.Time{}},
				{Name: "updated_before_filter", Doc: "Only return nodes updated before this time.", Optional: true, Default: time.Time{}},
				{Name: "last_busy_after_filter", Doc: "Only return nodes last busy at or after this time.", Optional: true, Default: time.Time{}},
				{Name: "last_busy_before_filter", Doc: "Only return nodes last busy before this time.", Optional: true, Default: time.Time{}},
				{Name: "reason_changed_after_filter", Doc: "Only return nodes whose reason changed at or after this time.", Optional: true, Default: time.Time{}},
				{Name: "reason_changed_before_filter", Doc: "Only return nodes whose reason changed before this time.", Optional: true, Default: time.Time{}},
			},
			[]scriptrt.Return{
				{Name: "nodes", Doc: "List of node objects."},
			},
			func(ctx workflow.Context, nodeFilter, stateFilter, reasonFilter, partitionFilter, reservationFilter string, exactNodes, exactStates, exactReasons, exactPartitions, exactReservations []string, waitForSync bool, updatedAfter, updatedBefore, lastBusyAfter, lastBusyBefore, reasonChangedAfter, reasonChangedBefore time.Time) ([]*slurm.Node, error) {
				var out []*slurm.Node
				for _, node := range cluster.ListNodes() {
					if !mcsSlurmNodeMatches(node, nodeFilter, stateFilter, reasonFilter, partitionFilter, reservationFilter, exactNodes, exactStates, exactReasons, exactPartitions, exactReservations, updatedAfter, updatedBefore, lastBusyAfter, lastBusyBefore, reasonChangedAfter, reasonChangedBefore) {
						continue
					}
					out = append(out, SlurmNode(cluster.ClusterID(), node))
				}
				return out, nil
			},
		),
		"get_drained_nodes": scriptrt.MakeStarFn(
			"Get drained simulated Slurm nodes.",
			[]scriptrt.Param{
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting drained nodes.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "nodes", Doc: "List of drained node objects."},
			},
			func(ctx workflow.Context, waitForSync bool) ([]*slurm.Node, error) {
				var out []*slurm.Node
				for _, node := range cluster.ListNodes() {
					if NodeIsDrained(node) {
						out = append(out, SlurmNode(cluster.ClusterID(), node))
					}
				}
				return out, nil
			},
		),
		"get_available_node": scriptrt.MakeStarFn(
			"Get a deterministic available simulated Slurm node.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting the available node.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "node", Doc: "The available node."},
			},
			func(ctx workflow.Context, waitForSync bool) (*slurm.Node, error) {
				node, ok := mcsAvailableNode(cluster)
				if !ok {
					return nil, fmt.Errorf("MCS Slurm get_available_node: no available nodes")
				}
				return SlurmNode(cluster.ClusterID(), node), nil
			},
		),
		"get_available_datacenter_node": scriptrt.MakeStarFn(
			"Get a deterministic available simulated datacenter node.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting the available datacenter node.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "node", Doc: "The available datacenter node."},
			},
			func(ctx workflow.Context, waitForSync bool) (*noderegistry.DatacenterNode, error) {
				node, ok := mcsAvailableNode(cluster)
				if !ok {
					return nil, fmt.Errorf("MCS Slurm get_available_datacenter_node: no available nodes")
				}
				return mcsDatacenterNode(cluster.ClusterID(), node, nil), nil
			},
		),
		"get_scontrol_node": scriptrt.MakeStarFn(
			"Get a simulated scontrol-capable datacenter node.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before getting the scontrol node.", Optional: true, Default: true},
			},
			[]scriptrt.Return{
				{Name: "node", Doc: "The scontrol-capable datacenter node."},
			},
			func(ctx workflow.Context, waitForSync bool) (*noderegistry.DatacenterNode, error) {
				node, ok := mcsScontrolNode(cluster)
				if !ok {
					return nil, fmt.Errorf("MCS Slurm get_scontrol_node: no nodes in simulated cluster")
				}
				return mcsDatacenterNode(cluster.ClusterID(), node, []string{"scontrol-host"}), nil
			},
		),
		"add_node_to_reservation": scriptrt.MakeStarFn(
			"Add a simulated node to a reservation.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "reservation", Doc: "The reservation name."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, reservation string, v2 bool, waitForSync bool) error {
				return MCSAddNodeToReservation(cluster, nodeID, reservation)
			},
		),
		"remove_all_and_add_new_reservation_batch": scriptrt.MakeStarFn(
			"Move simulated nodes to a reservation in batched Slurm reservation updates.",
			[]scriptrt.Param{
				{Name: "node_ids", Doc: "Node IDs to move."},
				{Name: "reservation_name", Doc: "The reservation name."},
				{Name: "safe_reservations_to_remove", Doc: "Reservations safe to remove. If empty, all reservations attached to the nodes are considered safe.", Optional: true, Default: []string{}},
				{Name: "wait_for_sync", Doc: "Whether to wait for slurm updates before reading current node reservations.", Optional: true, Default: true},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeIDs []string, reservation string, safe []string, waitForSync bool) error {
				return MCSRemoveAllAndAddNewReservationBatch(cluster, nodeIDs, reservation, safe)
			},
		),
		"remove_node_from_reservation": scriptrt.MakeStarFn(
			"Remove a simulated node from a reservation.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "reservation", Doc: "The reservation name."},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, reservation string, waitForSync bool) error {
				return MCSRemoveNodeFromReservation(cluster, nodeID, reservation)
			},
		),
		"remove_all_reservations": scriptrt.MakeStarFn(
			"Remove all reservations from a simulated node.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "safe_reservations_to_remove", Doc: "Reservations safe to remove.", Optional: true, Default: []string{}},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: true},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID string, v2 bool, safe []string, waitForSync bool) error {
				return MCSRemoveAllReservations(cluster, nodeID, safe)
			},
		),
		"remove_all_and_add_new_reservation": scriptrt.MakeStarFn(
			"Move a simulated node to one reservation.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "reservation", Doc: "The target reservation."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "safe_reservations_to_remove", Doc: "Reservations safe to remove.", Optional: true, Default: []string{}},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: true},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, reservation string, v2 bool, safe []string, waitForSync bool) error {
				return MCSMoveNodeToReservation(cluster, nodeID, reservation, safe)
			},
		),
		"set_slurm_state": scriptrt.MakeStarFn(
			"Set simulated Slurm state.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "state", Doc: "The Slurm state to set."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, state string, v2 bool, waitForSync bool) error {
				return MCSSetSlurmState(cluster, nodeID, state)
			},
		),
		"drain_node": scriptrt.MakeStarFn(
			"Drain a simulated Slurm node.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "reason", Doc: "The drain reason."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, reason string, v2 bool, waitForSync bool) error {
				return MCSDrainNode(cluster, nodeID, reason)
			},
		),
		"bulk_drain": scriptrt.MakeStarFn(
			"Drain a batch of simulated Slurm nodes.",
			[]scriptrt.Param{
				{Name: "node_ids", Doc: "Node IDs to drain."},
				{Name: "reason", Doc: "The drain reason."},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeIDs []string, reason string, waitForSync bool) error {
				for _, nodeID := range nodeIDs {
					if err := MCSDrainNode(cluster, nodeID, reason); err != nil {
						return err
					}
				}
				return nil
			},
		),
		"bulk_set_slurm_state": scriptrt.MakeStarFn(
			"Set the same simulated Slurm state on a batch of nodes.",
			[]scriptrt.Param{
				{Name: "node_ids", Doc: "Node IDs to update."},
				{Name: "state", Doc: "The Slurm state to set."},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{{Name: "result", Doc: "Bulk state update result."}},
			func(ctx workflow.Context, nodeIDs []string, state string, waitForSync bool) (*slurm.BulkSetSlurmStateResult, error) {
				beforeStates := map[string][]string{}
				for _, nodeID := range nodeIDs {
					node, ok := cluster.GetNode(nodeID)
					if !ok {
						return nil, fmt.Errorf("MCS Slurm bulk_set_slurm_state: node %q not found", nodeID)
					}
					beforeStates[nodeID] = mcsrender.SlurmStateParts(node)
				}

				for _, nodeID := range nodeIDs {
					if err := MCSSetSlurmState(cluster, nodeID, state); err != nil {
						return nil, err
					}
				}

				result := &slurm.BulkSetSlurmStateResult{
					Status:        "success",
					Summary:       &slurm.BulkSetSlurmStateSummary{Total: len(nodeIDs)},
					WorkflowRunID: workflow.GetInfo(ctx).WorkflowExecution.RunID,
					Timestamp:     workflow.Now(ctx),
				}
				for _, nodeID := range nodeIDs {
					node, ok := cluster.GetNode(nodeID)
					if !ok {
						return nil, fmt.Errorf("MCS Slurm bulk_set_slurm_state: node %q not found after update", nodeID)
					}
					currentState := mcsrender.SlurmStateParts(node)
					success := slurm.ScontrolStatesMatchRequestedState(currentState, state)
					if success {
						result.Summary.Succeeded++
					} else {
						result.Summary.Failed++
					}
					nodeResult := &slurm.BulkSetSlurmStateNodeResult{
						NodeID:         nodeID,
						RequestedState: state,
						PreviousState:  slurm.FormatScontrolStates(beforeStates[nodeID]),
						CurrentState:   slurm.FormatScontrolStates(currentState),
						Success:        success,
						Reason:         node.DrainReason,
					}
					result.Results = append(result.Results, nodeResult)
				}
				if result.Summary.Failed > 0 {
					if result.Summary.Succeeded > 0 {
						result.Status = "partial_success"
					} else {
						result.Status = "failed"
					}
				}
				return result, nil
			},
		),
		"add_tag_to_drain_reason": scriptrt.MakeStarFn(
			"Add a tag to a simulated Slurm drain reason.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "tag", Doc: "The tag to add."},
				{Name: "reason", Doc: "The message to add."},
				{Name: "v2", Doc: "Whether to use the v2 implementation.", Optional: true, Default: false},
				{Name: "wait_for_sync", Doc: "Whether to wait for sync.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, tag, message string, v2 bool, waitForSync bool) error {
				return MCSAddTagToDrainReason(cluster, nodeID, tag, message)
			},
		),
		"on_drain_node": scriptrt.MakeStarFn(
			"Accept a drain-callback registration without running the trigger; tests drive the dispatcher themselves.",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "The name of the callback to register"},
				{Name: "workflow", Doc: "The workflow to launch when a node is drained"},
				{Name: "drain_cooldown_duration", Doc: "The duration to wait before draining the node"},
				{Name: "dry_run", Doc: "Whether to run the workflow in dry-run mode", Optional: true, Default: true},
				{Name: "exclude_node_fn", Doc: "A function to exclude a node from the callback", Optional: true, Default: nil},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, callbackName string, wf starlark.Value, drainCooldownDurationStr string, dryRun bool, excludeNodeFn *starlark.Function) error {
				return nil
			},
		),
		// Registrations run at script load time, so a script calling
		// on_reserve_node cannot be loaded under MCS at all without this --
		// same reason on_drain_node has a hook. The body is a no-op; tests
		// drive the dispatcher themselves.
		//
		// The optional params must be typed *starlark.Function, not loose
		// values: scriptrt reflects on the Go signature to resolve a nil
		// Default, and rejects nil for any other type (see scriptrt.MakeStarFn).
		"on_reserve_node": scriptrt.MakeStarFn(
			"Accept a reserve-callback registration without running the trigger; tests drive the dispatcher themselves.",
			[]scriptrt.Param{
				{Name: "callback_name", Doc: "The name of the callback to register"},
				{Name: "workflow", Doc: "The workflow to launch when a node enters the reservation"},
				{Name: "reservation_pattern", Doc: "The reservation name or pattern that triggers the callback"},
				{Name: "workflow_id_fn", Doc: "Optional function to compute the workflow ID", Optional: true, Default: nil},
				{Name: "error_handler_fn", Doc: "Optional function called when a workflow execution fails", Optional: true, Default: nil},
				{Name: "exclude_node_fn", Doc: "A function to exclude a node from the callback", Optional: true, Default: nil},
			},
			[]scriptrt.Return{},
			func(t *starlark.Thread, callbackName string, wf starlark.Value, reservationPattern string, workflowIDFn, errorHandlerFn, excludeNodeFn *starlark.Function) error {
				return nil
			},
		),
		"wait_for_node_state": scriptrt.MakeStarFn(
			"Immediately check a simulated node has reached a state.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "node_id", Doc: "The node ID of the node."},
				{Name: "desired_states", Doc: "Desired states."},
				{Name: "undesired_states", Doc: "Undesired states."},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID string, desiredStates, undesiredStates []string) error {
				return MCSWaitForNodeState(cluster, nodeID, desiredStates, undesiredStates)
			},
		),
		"wait_for_node_has_active_reservations": scriptrt.MakeStarFn(
			"Immediately check a simulated node has matching reservations.",
			[]scriptrt.Param{
				{Name: "cluster_id", Doc: "Deprecated; ignored. The simulated cluster is resolved internally.", Deprecated: true},
				{Name: "hostname", Doc: "The node hostname."},
				{Name: "desired_reservations", Doc: "Desired reservations."},
				{Name: "undesired_reservations", Doc: "Undesired reservations."},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID string, desiredReservations, undesiredReservations []string) error {
				return MCSWaitForNodeHasReservations(cluster, nodeID, desiredReservations, undesiredReservations)
			},
		),
		"wait_for_slurm_update": scriptrt.MakeStarFn(
			"Wait for simulated Slurm updates (MCS applies writes synchronously).",
			[]scriptrt.Param{
				{Name: "num_updates", Doc: "The number of updates to wait for."},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, numUpdates int) error {
				return nil
			},
		),
	}
	return testenv.NewMockModule("slurm", dict,
		scriptrt.MakeStarType("A slurm node", &slurm.Node{}),
		scriptrt.MakeStarType("Summary counts for a bulk Slurm state update.", &slurm.BulkSetSlurmStateSummary{}),
		scriptrt.MakeStarType("Per-node result for a bulk Slurm state update.", &slurm.BulkSetSlurmStateNodeResult{}),
		scriptrt.MakeStarType("Bulk Slurm state update result.", &slurm.BulkSetSlurmStateResult{}),
		scriptrt.MakeStarType("A parsed drain reason object containing tags.", &slurm.ParsedDrainReason{}),
		scriptrt.MakeStarType("A datacenter node object.", &noderegistry.DatacenterNode{}),
		scriptrt.MakeStarType("A datacenter node sync info object.", &noderegistry.SyncInfo{}),
		scriptrt.MakeStarType("A system node identifier object.", &noderegistry.SystemNodeIdentifier{}),
	)
}

// Domains returns a domains module backed by the simulated cluster.
func Domains(cluster *mcs.ClusterState) scriptrt.Module {
	return testenv.NewMockModule("domains", scriptrt.StarDict{
		"get_nodes": scriptrt.MakeStarFn(
			"Get all simulated node hostnames in a domain.",
			[]scriptrt.Param{
				{Name: "hostname", Doc: "Any hostname in the domain."},
				{Name: "cluster_id", Doc: "The Slurm scope identifier.", Optional: true, Default: ""},
			},
			[]scriptrt.Return{
				{Name: "hostnames", Doc: "All hostnames in the domain."},
			},
			func(ctx workflow.Context, hostname, requestedCluster string) ([]string, error) {
				if requestedCluster != "" {
					if err := mcsSlurmRequireCluster(cluster, requestedCluster, "domains.get_nodes"); err != nil {
						return nil, err
					}
				}
				return cluster.GetNodesInDomain(hostname)
			},
		),
		"perform": scriptrt.MakeStarFn(
			"Apply a function to each simulated node in a domain.",
			[]scriptrt.Param{
				{Name: "hostname", Doc: "Any hostname in the target domain."},
				{Name: "fn", Doc: "Function to apply to each node."},
				{Name: "exclude_triggering", Doc: "If true, skip the triggering hostname.", Optional: true, Default: true},
				{Name: "timeout", Doc: "Accepted for API compatibility; MCS applies operations synchronously.", Optional: true, Default: "10m"},
			},
			[]scriptrt.Return{
				{Name: "result", Doc: "PerformResult with succeeded and failed hostname lists."},
			},
			func(thread *starlark.Thread, hostname string, fn starlark.Callable, excludeTriggering bool, _ string) (*domains.PerformResult, error) {
				nodes, err := cluster.GetNodesInDomain(hostname)
				if err != nil {
					return nil, err
				}

				result := &domains.PerformResult{}
				for _, nodeID := range nodes {
					if excludeTriggering && nodeID == hostname {
						continue
					}
					if _, err := starlark.Call(thread, fn, starlark.Tuple{starlark.String(nodeID)}, nil); err != nil {
						result.Failed = append(result.Failed, nodeID)
						continue
					}
					result.Succeeded = append(result.Succeeded, nodeID)
				}
				return result, nil
			},
		),
	}, scriptrt.MakeStarType("Result of performing an operation across a domain", &domains.PerformResult{}))
}

func MCSAddNodeToReservation(cluster *mcs.ClusterState, nodeID, reservation string) error {
	if _, ok := cluster.GetNode(nodeID); !ok {
		return fmt.Errorf("MCS Slurm add reservation: node %q not found", nodeID)
	}
	command := fmt.Sprintf("scontrol update reservation=%s nodes+=%s", reservation, nodeID)
	if _, err := cluster.ResolveCommand(nodeID, command); err != nil {
		return fmt.Errorf("add node %q to reservation %q: %w", nodeID, reservation, err)
	}
	return nil
}

func mcsAddNodesToReservation(cluster *mcs.ClusterState, nodeIDs []string, reservation string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	nodeList := slurmutil.ConvertToNodeListSyntax(nodeIDs)
	command := fmt.Sprintf("scontrol update reservation=%s nodes+=%s", reservation, nodeList)
	if _, err := cluster.ResolveCommand(nodeIDs[0], command); err != nil {
		return fmt.Errorf("add nodes to reservation %q: %w", reservation, err)
	}
	return nil
}

func MCSRemoveAllAndAddNewReservationBatch(cluster *mcs.ClusterState, nodeIDs []string, reservation string, safeReservations []string) error {
	if len(nodeIDs) == 0 {
		return nil
	}
	safe := make(map[string]bool, len(safeReservations))
	for _, reservation := range safeReservations {
		safe[reservation] = true
	}

	nodeIDsByReservation := map[string][]string{}
	for _, nodeID := range nodeIDs {
		node, ok := cluster.GetNode(nodeID)
		if !ok {
			return fmt.Errorf("MCS Slurm move reservation: node %q not found", nodeID)
		}
		for oldReservation := range node.Reservations {
			if len(safe) > 0 && !safe[oldReservation] {
				continue
			}
			nodeIDsByReservation[oldReservation] = append(nodeIDsByReservation[oldReservation], nodeID)
		}
	}

	reservations := slices.Sorted(maps.Keys(nodeIDsByReservation))
	for _, oldReservation := range reservations {
		removeNodeIDs := nodeIDsByReservation[oldReservation]
		slices.Sort(removeNodeIDs)
		nodeList := slurmutil.ConvertToNodeListSyntax(removeNodeIDs)
		command := fmt.Sprintf("scontrol update reservation=%s nodes-=%s", oldReservation, nodeList)
		if _, err := cluster.ResolveCommand(nodeIDs[0], command); err != nil {
			return fmt.Errorf("remove nodes from reservation %q: %w", oldReservation, err)
		}
	}
	return mcsAddNodesToReservation(cluster, nodeIDs, reservation)
}

func MCSRemoveNodeFromReservation(cluster *mcs.ClusterState, nodeID, reservation string) error {
	if _, ok := cluster.GetNode(nodeID); !ok {
		return fmt.Errorf("MCS Slurm remove reservation: node %q not found", nodeID)
	}
	command := fmt.Sprintf("scontrol update reservation=%s nodes-=%s", reservation, nodeID)
	if _, err := cluster.ResolveCommand(nodeID, command); err != nil {
		return fmt.Errorf("remove node %q from reservation %q: %w", nodeID, reservation, err)
	}
	return nil
}

func MCSRemoveAllReservations(cluster *mcs.ClusterState, nodeID string, safeReservations []string) error {
	node, ok := cluster.GetNode(nodeID)
	if !ok {
		return fmt.Errorf("MCS Slurm remove reservations: node %q not found", nodeID)
	}
	for reservation := range node.Reservations {
		if len(safeReservations) > 0 && !slices.Contains(safeReservations, reservation) {
			continue
		}
		if err := MCSRemoveNodeFromReservation(cluster, nodeID, reservation); err != nil {
			return err
		}
	}
	return nil
}

func MCSMoveNodeToReservation(cluster *mcs.ClusterState, nodeID, reservation string, safeReservations ...[]string) error {
	safe := []string(nil)
	if len(safeReservations) > 0 {
		safe = safeReservations[0]
	}
	if err := MCSRemoveAllReservations(cluster, nodeID, safe); err != nil {
		return err
	}
	if reservation == "" {
		return nil
	}
	return MCSAddNodeToReservation(cluster, nodeID, reservation)
}

func MCSSetSlurmState(cluster *mcs.ClusterState, nodeID, state string) error {
	command := fmt.Sprintf("scontrol update NodeName=%s state=%s", nodeID, state)
	if _, err := cluster.ResolveCommand(nodeID, command); err != nil {
		return fmt.Errorf("set node %q Slurm state to %q: %w", nodeID, state, err)
	}
	return nil
}

func MCSDrainNode(cluster *mcs.ClusterState, nodeID, reason string) error {
	escapedReason := strings.ReplaceAll(reason, `"`, `\"`)
	command := fmt.Sprintf(`scontrol update NodeName=%s state=DRAIN reason="%s"`, nodeID, escapedReason)
	if _, err := cluster.ResolveCommand(nodeID, command); err != nil {
		return fmt.Errorf("drain node %q: %w", nodeID, err)
	}
	return nil
}

func MCSResumeNode(cluster *mcs.ClusterState, nodeID string) error {
	command := fmt.Sprintf("scontrol update NodeName=%s state=RESUME", nodeID)
	if _, err := cluster.ResolveCommand(nodeID, command); err != nil {
		return fmt.Errorf("resume node %q: %w", nodeID, err)
	}
	return nil
}

func MCSAddTagToDrainReason(cluster *mcs.ClusterState, nodeID, tag, message string) error {
	node, ok := cluster.GetNode(nodeID)
	if !ok {
		return fmt.Errorf("MCS Slurm add tag to drain reason: node %q not found", nodeID)
	}
	newReason := fmt.Sprintf("[%s] %s", tag, message)
	if node.DrainReason != "" {
		newReason = fmt.Sprintf("%s; %s", newReason, node.DrainReason)
	}
	return MCSDrainNode(cluster, nodeID, newReason)
}

func MCSWaitForNodeState(cluster *mcs.ClusterState, nodeID string, desiredStates, undesiredStates []string) error {
	node, ok := cluster.GetNode(nodeID)
	if !ok {
		return fmt.Errorf("MCS Slurm wait for node state: node %q not found", nodeID)
	}
	if len(desiredStates) > 0 && !mcsNodeMatchesStates(node, desiredStates) {
		return fmt.Errorf("MCS Slurm wait for node state: node %q states %v do not match desired %v", nodeID, mcsrender.SlurmStateParts(node), desiredStates)
	}
	if len(undesiredStates) > 0 && mcsNodeMatchesStates(node, undesiredStates) {
		return fmt.Errorf("MCS Slurm wait for node state: node %q states %v match undesired %v", nodeID, mcsrender.SlurmStateParts(node), undesiredStates)
	}
	return nil
}

func MCSWaitForNodeHasReservations(cluster *mcs.ClusterState, nodeID string, desiredReservations, undesiredReservations []string) error {
	node, ok := cluster.GetNode(nodeID)
	if !ok {
		return fmt.Errorf("MCS Slurm wait for reservations: node %q not found", nodeID)
	}
	if len(desiredReservations) > 0 && !mcsNodeMatchesReservations(node, desiredReservations) {
		return fmt.Errorf("MCS Slurm wait for reservations: node %q reservations %v do not match desired %v", nodeID, mcsrender.SlurmReservations(node), desiredReservations)
	}
	if len(undesiredReservations) > 0 && mcsNodeMatchesReservations(node, undesiredReservations) {
		return fmt.Errorf("MCS Slurm wait for reservations: node %q reservations %v match undesired %v", nodeID, mcsrender.SlurmReservations(node), undesiredReservations)
	}
	return nil
}

func mcsSlurmRequireCluster(cluster *mcs.ClusterState, requestedCluster, function string) error {
	if requestedCluster == "" || requestedCluster == cluster.ClusterID() {
		return nil
	}
	return fmt.Errorf("MCS Slurm %s: cluster %q does not match simulated cluster %q", function, requestedCluster, cluster.ClusterID())
}

// SlurmNode converts simulated node state into the Slurm module's node shape.
func SlurmNode(clusterID string, node mcs.NodeState) *slurm.Node {
	return &slurm.Node{
		ClusterID:          clusterID,
		NodeID:             node.ID,
		ScontrolState:      mcsrender.SlurmStateParts(node),
		ActiveReservations: mcsrender.SlurmReservations(node),
		Partitions:         mcsrender.SlurmPartitions(node),
		Stale:              node.Stale,
		Reason:             node.DrainReason,
		ReasonChangedAt:    node.ReasonChangedAt,
		UpdatedAt:          node.UpdatedAt,
		LastBusyAt:         node.LastBusyAt,
	}
}

func mcsDatacenterNode(clusterID string, node mcs.NodeState, tags []string) *noderegistry.DatacenterNode {
	now := time.Now()
	return &noderegistry.DatacenterNode{
		DatacenterNodeID: node.ID,
		ClusterID:        clusterID,
		Hostname:         node.ID,
		UpdatedAt:        node.UpdatedAt,
		Identifiers: map[string]*noderegistry.SystemNodeIdentifier{
			"slurm": {
				DatacenterNodeID: node.ID,
				SystemName:       "slurm",
				SystemNodeID:     node.ID,
				UpdatedAt:        node.UpdatedAt,
			},
		},
		Tags: tags,
		Sync: noderegistry.SyncInfo{
			Status:       noderegistry.SyncStatusCurrent,
			LastSyncedAt: &now,
			SyncedBy:     "mcs",
		},
	}
}

func mcsSlurmNodeMatches(node mcs.NodeState, nodeFilter, stateFilter, reasonFilter, partitionFilter, reservationFilter string, exactNodes, exactStates, exactReasons, exactPartitions, exactReservations []string, updatedAfter, updatedBefore, lastBusyAfter, lastBusyBefore, reasonChangedAfter, reasonChangedBefore time.Time) bool {
	if nodeFilter != "" && !slices.Contains(mcs.ExpandSlurmHostlist(nodeFilter), node.ID) {
		return false
	}
	if len(exactNodes) > 0 && !slices.Contains(exactNodes, node.ID) {
		return false
	}
	if stateFilter != "" && !mcsScontrolStateContains(node, stateFilter) {
		return false
	}
	if len(exactStates) > 0 && !mcsNodeMatchesStates(node, exactStates) {
		return false
	}
	if reasonFilter != "" && !strings.Contains(node.DrainReason, reasonFilter) {
		return false
	}
	if len(exactReasons) > 0 && !slices.Contains(exactReasons, node.DrainReason) {
		return false
	}
	if partitionFilter != "" && !mcsPartitionContains(node, partitionFilter) {
		return false
	}
	if len(exactPartitions) > 0 && !mcsNodeMatchesPartitions(node, exactPartitions) {
		return false
	}
	if reservationFilter != "" && !mcsReservationContains(node.Reservations, reservationFilter) {
		return false
	}
	if len(exactReservations) > 0 && !mcsNodeMatchesReservations(node, exactReservations) {
		return false
	}
	if !mcsTimeFilterMatches(node.UpdatedAt, updatedAfter, updatedBefore) {
		return false
	}
	if !mcsTimeFilterMatches(node.LastBusyAt, lastBusyAfter, lastBusyBefore) {
		return false
	}
	if !mcsTimeFilterMatches(node.ReasonChangedAt, reasonChangedAfter, reasonChangedBefore) {
		return false
	}
	return true
}

func mcsTimeFilterMatches(value, after, before time.Time) bool {
	if !after.IsZero() && value.Before(after) {
		return false
	}
	if !before.IsZero() && !value.Before(before) {
		return false
	}
	return true
}

func mcsAvailableNode(cluster *mcs.ClusterState) (mcs.NodeState, bool) {
	nodes := cluster.ListNodes()
	slices.SortFunc(nodes, func(a, b mcs.NodeState) int {
		return strings.Compare(a.ID, b.ID)
	})
	for _, node := range nodes {
		if node.Stale || node.SlurmState == mcs.SlurmDown || NodeIsDrained(node) {
			continue
		}
		return node, true
	}
	return mcs.NodeState{}, false
}

func mcsScontrolNode(cluster *mcs.ClusterState) (mcs.NodeState, bool) {
	nodes := cluster.ListNodes()
	slices.SortFunc(nodes, func(a, b mcs.NodeState) int {
		return strings.Compare(a.ID, b.ID)
	})
	for _, node := range nodes {
		lower := strings.ToLower(node.ID)
		if strings.Contains(lower, "scontrol") || strings.Contains(lower, "slurm-ctl") {
			return node, true
		}
	}
	if len(nodes) > 0 {
		return nodes[0], true
	}
	return mcs.NodeState{}, false
}

// NodeIsDrained reports whether the simulated node is drained or carries the drain flag.
func NodeIsDrained(node mcs.NodeState) bool {
	return node.SlurmState == mcs.SlurmDrained || node.SlurmFlags[mcs.SlurmFlagDrain]
}

func mcsScontrolStateContains(node mcs.NodeState, stateFilter string) bool {
	stateFilter = strings.ToUpper(stateFilter)
	for _, state := range mcsrender.SlurmStateParts(node) {
		if strings.Contains(strings.ToUpper(state), stateFilter) {
			return true
		}
	}
	return false
}

func mcsNodeMatchesStates(node mcs.NodeState, states []string) bool {
	if len(states) == 0 {
		return true
	}
	want := make(map[string]bool, len(states))
	for _, state := range states {
		want[strings.ToUpper(state)] = true
	}
	for _, state := range mcsrender.SlurmStateParts(node) {
		if want[strings.ToUpper(state)] {
			return true
		}
	}
	return false
}

func mcsNodeMatchesReservations(node mcs.NodeState, reservations []string) bool {
	for _, reservation := range reservations {
		if node.Reservations[reservation] {
			return true
		}
	}
	return false
}

func mcsReservationContains(reservations map[string]bool, filter string) bool {
	for reservation, enabled := range reservations {
		if enabled && strings.Contains(reservation, filter) {
			return true
		}
	}
	return false
}

func mcsPartitionContains(node mcs.NodeState, filter string) bool {
	for _, partition := range mcsrender.SlurmPartitions(node) {
		if strings.Contains(partition, filter) {
			return true
		}
	}
	return false
}

func mcsNodeMatchesPartitions(node mcs.NodeState, partitions []string) bool {
	for _, partition := range partitions {
		if slices.Contains(mcsrender.SlurmPartitions(node), partition) {
			return true
		}
	}
	return false
}
