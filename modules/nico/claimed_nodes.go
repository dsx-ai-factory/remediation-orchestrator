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

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// ClaimedNode is one instance claimed into a data hall's tenant-operations
// VPC, reported as NICo has it. Serial joins the instance to the node
// registry, because NICo itself carries no hostname; IP is the instance's
// overlay address, the only address Remediation Orchestrator can reach the
// machine on while it is claimed. Labels pass through unchanged — consumers
// with a label contract (e.g. the screening pipeline's claim labels) project
// their own view on top.
//
// It is a trimmed projection of Instance, kept separate for two reasons: the
// caller names a data hall rather than a VPC, which only this module can
// resolve, and every activity result is recorded permanently in workflow
// history, so a poll that runs every few minutes should not record each
// instance's full Machine relation. Use list_instances for the raw record of
// a VPC you can already name.
type ClaimedNode struct {
	Serial     string `json:"serial"`
	MachineID  string `json:"machine_id"`
	InstanceID string `json:"instance_id"`
	// OverlayIP is the zero Addr while the instance is still converging and
	// has no overlay address yet; check IsValid before dialing.
	OverlayIP netip.Addr        `json:"overlay_ip,omitzero"`
	Status    string            `json:"status,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
	// DataHall is stamped after retrieval with the connection the node was
	// listed from.
	DataHall string `json:"data_hall,omitempty"`
}

func (n *ClaimedNode) Attrs() scriptrt.StarDict {
	overlayIP := ""
	if n.OverlayIP.IsValid() {
		overlayIP = n.OverlayIP.String()
	}
	return scriptrt.StarDict{
		"serial":      scriptrt.MakeStarValue("Hardware serial number (node registry join key)", n.Serial),
		"machine_id":  scriptrt.MakeStarValue("NICo machine ID", n.MachineID),
		"instance_id": scriptrt.MakeStarValue("NICo instance UUID", n.InstanceID),
		"overlay_ip":  scriptrt.MakeStarValue("Overlay IP Remediation Orchestrator can reach the machine on while claimed; empty while the instance is still resolving one", overlayIP),
		"status":      scriptrt.MakeStarValue("NICo instance status (e.g. Ready)", n.Status),
		"labels":      scriptrt.MakeStarValue("Instance labels as NICo reports them", n.Labels),
		"data_hall":   scriptrt.MakeStarValue("Source data hall label", n.DataHall),
	}
}

// ListClaimedNodesArgs names the data hall whose claimed nodes to list.
type ListClaimedNodesArgs struct {
	DataHall string `json:"data_hall"`
	// Status keeps only nodes whose instance status matches (use
	// InstanceStatusReady for the common case); empty keeps every claimed
	// node. It is passed through to NICo's instance listing as its status
	// query parameter, so matching semantics are NICo's.
	Status string `json:"status,omitempty"`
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

// ListClaimedNodesCtx lists the instances claimed into dataHall's
// tenant-operations VPC and projects each onto its selection-facing fields.
// A nonempty status narrows the listing to that instance status server-side.
// Instances without an overlay IP are included with a zero OverlayIP — they
// are still resolving an address, not absent. An instance with no resolvable
// serial is skipped with a warning: nothing downstream can identify it, but
// one broken relation must not stop the hall from being listed.
//
// It performs live NICo I/O and must not be called from workflow code.
func (m *Module) ListClaimedNodesCtx(ctx context.Context, dataHall, status string) ([]ClaimedNode, error) {
	return m.activities.listClaimedNodes(ctx, dataHall, status)
}

// listClaimedNodesActivity backs the nico.list_claimed_nodes Starlark binding:
// it lists the nodes claimed into one data hall's tenant-operations VPC,
// reported as NICo has them.
func (a *activities) listClaimedNodesActivity(ctx context.Context, args ListClaimedNodesArgs) (*ListClaimedNodesResult, error) {
	entry, err := a.routeEntry(args.DataHall)
	if err != nil {
		return nil, err
	}
	nodes, err := a.listClaimedNodes(ctx, entry.cluster, args.Status)
	if err != nil {
		return &ListClaimedNodesResult{Success: false, Error: err.Error()}, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.list_claimed_nodes: ok",
		"data_hall", entry.cluster, "site_id", entry.siteID, "status_filter", args.Status, "count", len(nodes))
	return &ListClaimedNodesResult{Success: true, Nodes: nodes, Count: len(nodes)}, nil
}

func (a *activities) listClaimedNodes(ctx context.Context, dataHall, status string) ([]ClaimedNode, error) {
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
	instances, err := listAllInstancesInVPC(ctx, client, InstanceFilter{VPCID: vpcID, Status: status})
	if err != nil {
		return nil, err
	}

	nodes := make([]ClaimedNode, 0, len(instances))
	for _, instance := range instances {
		if instance.Machine == nil || instance.Machine.SerialNumber == "" {
			// Without a serial nothing downstream can identify the node, but
			// one broken relation must not stop the whole hall from being
			// listed (and screened) forever — same stance as an unparseable
			// address below.
			slog.Warn("nico.list_claimed_nodes: claimed instance has no resolvable serial number; skipped",
				"data_hall", entry.cluster, "vpc_id", vpcID, "instance_id", instance.ID)
			continue
		}
		// collectInterfaceIPAddresses flattens every interface in arbitrary
		// order, so no index is privileged: take the first address that parses
		// rather than giving up on one malformed entry.
		var ip netip.Addr
		ips := collectInterfaceIPAddresses(instance.Interfaces)
		for _, candidate := range ips {
			parsed, parseErr := netip.ParseAddr(candidate)
			if parseErr != nil {
				slog.Debug("nico.list_claimed_nodes: claimed instance reported an unparseable address",
					"data_hall", entry.cluster, "instance_id", instance.ID, "serial", instance.Machine.SerialNumber, "ip", candidate, "error", parseErr)
				continue
			}
			ip = parsed
			break
		}
		// A node with no address — none reported yet, or none parseable — is
		// still claimed, just not dialable: keep it with a zero OverlayIP so
		// claimed capacity never disappears from the list, and let callers
		// classify on OverlayIP (or Status).
		nodes = append(nodes, ClaimedNode{
			Serial:     instance.Machine.SerialNumber,
			MachineID:  instance.Machine.ID,
			InstanceID: instance.ID,
			OverlayIP:  ip,
			Status:     instance.Status,
			Labels:     instance.Labels,
			DataHall:   entry.cluster,
		})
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
	dict["INSTANCE_STATUS_READY"] = scriptrt.MakeStarValue(
		"NICo instance status meaning provisioned and usable; pass as the status filter to nico.list_claimed_nodes", InstanceStatusReady)
	dict["list_claimed_nodes"] = scriptrt.MakeStarFn(
		"List the nodes claimed into a data hall's tenant-operations VPC, as NICo reports them: "+
			"hardware serial (node registry join key), NICo machine and instance IDs, instance "+
			"status and labels, and the overlay IP Remediation Orchestrator can reach each machine on while it is "+
			"claimed (empty while the instance is still resolving one). "+
			"Example: r = nico.list_claimed_nodes(\"dh1\"); "+
			"ip_by_serial = {n.serial: n.overlay_ip for n in r.nodes if n.overlay_ip}",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "status", Doc: "Keep only nodes whose instance status matches exactly (e.g. \"Ready\"); empty keeps all.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "result", Doc: "ListClaimedNodesResult with the claimed nodes and source data hall."}},
		func(ctx workflow.Context, dataHall, status string) (*ListClaimedNodesResult, error) {
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listClaimedNodesActFn(ctx, ListClaimedNodesArgs{DataHall: dataHall, Status: status}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_claimed_nodes activity failed: %w", err)
			}
			return result, nil
		},
	)
}
