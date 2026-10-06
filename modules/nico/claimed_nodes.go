// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// ClaimedNode is the selection-facing projection of one instance claimed into
// a data hall's break-fix VPC: effectively a serial-to-IP mapping. Serial joins
// the instance to the node registry, because NICo carries no hostname; IP is
// the instance's overlay address, the only address Remediation Orchestrator can reach the
// machine on while it is claimed.
type ClaimedNode struct {
	Serial     string     `json:"serial"`
	MachineID  string     `json:"machine_id"`
	InstanceID string     `json:"instance_id"`
	OverlayIP  netip.Addr `json:"overlay_ip"`
	// DataHall is stamped after retrieval with the connection the node was
	// listed from.
	DataHall string `json:"data_hall,omitempty"`
}

func (n *ClaimedNode) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"serial":      scriptrt.MakeStarValue("Hardware serial number (node registry join key)", n.Serial),
		"machine_id":  scriptrt.MakeStarValue("NICo machine ID", n.MachineID),
		"instance_id": scriptrt.MakeStarValue("NICo instance UUID", n.InstanceID),
		"overlay_ip":  scriptrt.MakeStarValue("Overlay IP Maestro can reach the machine on while claimed", n.OverlayIP.String()),
		"data_hall":   scriptrt.MakeStarValue("Source data hall label", n.DataHall),
	}
}

// ListClaimedNodesArgs names the data hall whose claimed nodes to list.
type ListClaimedNodesArgs struct {
	DataHall string `json:"data_hall"`
}

// ListClaimedNodesResult contains the nodes claimed into one site's
// tenant-operations VPC.
type ListClaimedNodesResult struct {
	Success        bool          `json:"success"`
	PartialFailure bool          `json:"partial_failure,omitempty"`
	Error          string        `json:"error,omitempty"`
	Nodes          []ClaimedNode `json:"nodes,omitempty"`
	Count          int           `json:"count"`
}

func (r *ListClaimedNodesResult) Attrs() scriptrt.StarDict {
	nodes := make([]interface{}, len(r.Nodes))
	for i := range r.Nodes {
		nodes[i] = &r.Nodes[i]
	}
	return scriptrt.StarDict{
		"success":         scriptrt.MakeStarValue("Whether the call to the named data hall succeeded", r.Success),
		"partial_failure": scriptrt.MakeStarValue("Retained for compatibility; always false because a call lists exactly one data hall", r.PartialFailure),
		"error":           scriptrt.MakeStarValue("Error message if failed", r.Error),
		"nodes":           scriptrt.MakeStarValue("Nodes claimed into each hall's tenant-operations VPC (each carries its source in .data_hall)", nodes),
		"count":           scriptrt.MakeStarValue("Number of claimed nodes returned", r.Count),
	}
}

// DataHalls returns the configured data hall labels in configuration order,
// so selection UIs can offer them without reaching into module config.
func (m *Module) DataHalls() []string {
	halls := make([]string, len(m.activities.halls))
	for i := range m.activities.halls {
		halls[i] = m.activities.halls[i].cluster
	}
	return halls
}

// ListClaimedNodesCtx lists the instances claimed into dataHall's break-fix
// VPC and projects each onto its selection-facing fields. Instances without an
// overlay IP are unreachable and therefore excluded, but logged so claimed
// capacity never disappears silently. A missing Machine relation is an error:
// without the serial nothing downstream can identify the node.
//
// It performs live NICo I/O and must not be called from workflow code.
func (m *Module) ListClaimedNodesCtx(ctx context.Context, dataHall string) ([]ClaimedNode, error) {
	return m.activities.listClaimedNodes(ctx, dataHall)
}

// listClaimedNodesActivity backs the nico.list_claimed_nodes Starlark binding:
// it lists the nodes claimed into one data hall's tenant-operations VPC so
// workflow scripts can map hostnames to reachable overlay IPs at connect time.
func (a *activities) listClaimedNodesActivity(ctx context.Context, args ListClaimedNodesArgs) (*ListClaimedNodesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	nodes, err := a.listClaimedNodes(ctx, entry.cluster)
	if err != nil {
		return &ListClaimedNodesResult{Success: false, Error: err.Error()}, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.list_claimed_nodes: ok",
		"data_hall", entry.cluster, "site_id", entry.siteID, "count", len(nodes))
	return &ListClaimedNodesResult{Success: true, Nodes: nodes, Count: len(nodes)}, nil
}

func (a *activities) listClaimedNodes(ctx context.Context, dataHall string) ([]ClaimedNode, error) {
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, err
	}
	if entry.siteID == "" {
		return nil, nonRetryableNICoError(fmt.Errorf("site_id is not configured for data hall %q", entry.cluster))
	}
	vpcID, err := deriveTenantOperationsVPCID(entry.siteID)
	if err != nil {
		return nil, nonRetryableNICoError(fmt.Errorf("derive tenant operations VPC ID for data hall %q: %w", entry.cluster, err))
	}
	client, err := entry.Client()
	if err != nil {
		return nil, err
	}
	instances, err := listAllInstancesInVPC(ctx, client, vpcID, "")
	if err != nil {
		return nil, err
	}

	nodes := make([]ClaimedNode, 0, len(instances))
	withoutIP := 0
	for _, instance := range instances {
		if instance.Machine == nil {
			return nil, nonRetryableNICoError(fmt.Errorf("instance %q in break-fix VPC %q has no embedded machine relation; cannot resolve its serial number", instance.ID, vpcID))
		}
		if instance.Machine.SerialNumber == "" {
			return nil, nonRetryableNICoError(fmt.Errorf("machine %q of instance %q in break-fix VPC %q has no serial number", instance.Machine.ID, instance.ID, vpcID))
		}
		ips := collectInterfaceIPAddresses(instance.Interfaces)
		if len(ips) == 0 {
			withoutIP++
			slog.Warn("nico.list_claimed_nodes: claimed instance has no overlay IP; excluded from selection",
				"data_hall", entry.cluster, "instance_id", instance.ID, "serial", instance.Machine.SerialNumber)
			continue
		}
		ip, err := netip.ParseAddr(ips[0])
		if err != nil {
			return nil, nonRetryableNICoError(fmt.Errorf("parse overlay IP %q of instance %q in break-fix VPC %q: %w", ips[0], instance.ID, vpcID, err))
		}
		nodes = append(nodes, ClaimedNode{
			Serial:     instance.Machine.SerialNumber,
			MachineID:  instance.Machine.ID,
			InstanceID: instance.ID,
			OverlayIP:  ip,
			DataHall:   entry.cluster,
		})
	}
	if withoutIP > 0 {
		slog.Warn("nico.list_claimed_nodes: claimed instances excluded from selection for missing overlay IPs",
			"data_hall", entry.cluster, "vpc_id", vpcID, "excluded", withoutIP, "selectable", len(nodes))
	}
	return nodes, nil
}

func (m *Module) registerClaimedNodeActivities(w worker.Worker, moduleName string) {
	m.listClaimedNodesActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_claimed_nodes",
		m.activities.listClaimedNodesActivity, temporalutil.DefaultFastTimeout,
	)
}

func claimedNodeStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A node claimed into a site's tenant-operations VPC", &ClaimedNode{}),
		scriptrt.MakeStarType("Result of nico.list_claimed_nodes()", &ListClaimedNodesResult{}),
	}
}

func (m *Module) addClaimedNodeBindings(dict scriptrt.StarDict) {
	dict["list_claimed_nodes"] = scriptrt.MakeStarFn(
		"List the nodes claimed into a data hall's tenant-operations VPC: hardware serial "+
			"(node registry join key), NICo machine and instance IDs, and the overlay IP Maestro "+
			"can reach each machine on while it is claimed. Screen-test scripts use this to map "+
			"selected hostnames to SSH-able addresses at connect time (hostname resolves to serial "+
			"via the node registry). Example: r = nico.list_claimed_nodes(\"dh1\"); "+
			"ip_by_serial = {n.serial: n.overlay_ip for n in r.nodes}",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
		},
		[]scriptrt.Return{{Name: "result", Doc: "ListClaimedNodesResult with the claimed nodes and source data hall."}},
		func(ctx workflow.Context, dataHall string) (*ListClaimedNodesResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listClaimedNodesActFn(ctx, ListClaimedNodesArgs{DataHall: dataHall}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_claimed_nodes activity failed: %w", err)
			}
			return result, nil
		},
	)
}
