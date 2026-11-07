// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/nico"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Instance labels the DSX claim workflow writes when it provisions a NICo
// instance for screening. The request and hold IDs tie the instance back to
// its external-validation hold in NICo, so the release workflow can complete
// the validation attempt and close the hold when screening finishes.
// Hostnames are deliberately not part of the label contract; screening
// resolves them from the node registry by serial.
const (
	ClaimLabelExternalValidationRequestID = "external_validation_request_id"
	ClaimLabelExternalValidationHoldID    = "external_validation_hold_id"
)

// ClaimedNode is screening's projection of a NICo claimed instance: the
// external-validation claim labels promoted to typed fields, the hostname
// joined from the node registry by serial, other labels dropped.
type ClaimedNode struct {
	Serial     string `json:"serial"`
	MachineID  string `json:"machine_id,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	// OverlayIP is the zero Addr until the instance has an overlay address.
	OverlayIP                   netip.Addr `json:"overlay_ip,omitzero"`
	Status                      string     `json:"status,omitempty"`
	Hostname                    string     `json:"hostname,omitempty"`
	ExternalValidationRequestID string     `json:"external_validation_request_id,omitempty"`
	ExternalValidationHoldID    string     `json:"external_validation_hold_id,omitempty"`
	DataHall                    string     `json:"data_hall,omitempty"`
}

// unusableReason reports why screening must not use this node, or "" when the
// whole projection is valid. NICo marks every response field optional, so
// this is the only guarantee consumers get. requireReady adds the checks that
// only hold for provisioned capacity: Ready status and a dialable overlay IP
// (a converging instance legitimately has neither).
func (n ClaimedNode) unusableReason(requireReady bool) string {
	switch {
	case n.Serial == "":
		return "no machine serial"
	case n.MachineID == "":
		return "no machine ID"
	case n.InstanceID == "":
		return "no instance ID"
	case requireReady && !n.OverlayIP.IsValid():
		return "no usable overlay IP"
	case requireReady && n.Status != nico.InstanceStatusReady:
		return "instance is not Ready"
	case n.ExternalValidationRequestID == "":
		return "no " + ClaimLabelExternalValidationRequestID + " label"
	case n.ExternalValidationHoldID == "":
		return "no " + ClaimLabelExternalValidationHoldID + " label"
	case n.DataHall == "":
		return "no data hall"
	}
	return ""
}

// instanceOverlayIP returns the instance's address in its own (break-fix)
// VPC, or the zero Addr when it has none yet. An interface that names another
// VPC is never used. An interface that names the instance's VPC wins; one
// with no VPCID (NICo leaves it empty when the caller picked the network
// explicitly) is kept as a fallback.
func instanceOverlayIP(instance *nico.Instance) netip.Addr {
	var fallback netip.Addr
	for _, instanceInterface := range instance.Interfaces {
		if instanceInterface.VPCID != "" && instanceInterface.VPCID != instance.VPCID {
			continue
		}
		address := firstParseableAddr(instanceInterface.IPAddresses)
		if !address.IsValid() {
			continue
		}
		if instanceInterface.VPCID != "" {
			return address
		}
		if !fallback.IsValid() {
			fallback = address
		}
	}
	return fallback
}

func firstParseableAddr(candidates []string) netip.Addr {
	for _, candidate := range candidates {
		if parsed, err := netip.ParseAddr(candidate); err == nil {
			return parsed
		}
	}
	return netip.Addr{}
}

// projectClaimedNode builds screening's view of one NICo instance listed from
// dataHall. Missing relations leave fields empty for unusableReason to reject;
// whitespace-only labels count as absent.
func projectClaimedNode(instance *nico.Instance, dataHall string) ClaimedNode {
	node := ClaimedNode{
		InstanceID:                  instance.ID,
		OverlayIP:                   instanceOverlayIP(instance),
		Status:                      instance.Status,
		ExternalValidationRequestID: strings.TrimSpace(instance.Labels[ClaimLabelExternalValidationRequestID]),
		ExternalValidationHoldID:    strings.TrimSpace(instance.Labels[ClaimLabelExternalValidationHoldID]),
		DataHall:                    dataHall,
	}
	if instance.Machine != nil {
		node.Serial = instance.Machine.SerialNumber
		node.MachineID = instance.Machine.ID
	}
	return node
}

// getClaimedNodes lists the claimed nodes screening may use. dataHall names one
// hall; empty sweeps every configured hall. status narrows the listing
// server-side; nico.InstanceStatusReady additionally requires a dialable
// overlay IP, while empty keeps every status so a consumer can classify nodes
// mid-repair or still converging. Instances with an incomplete projection are
// logged and omitted.
func (m *Module) getClaimedNodes(ctx context.Context, dataHall, status string) ([]ClaimedNode, error) {
	if !m.claimScoped() {
		return nil, invalidNodeSelectionError("claimed-node selection requires claim_scoped_selection_enabled in the screentest module config (and the nico module)")
	}
	halls := []string{dataHall}
	if dataHall == "" {
		halls = m.availableDataHalls()
	}
	requireReady := status == nico.InstanceStatusReady
	var claimed []ClaimedNode
	for _, hall := range halls {
		// The provider classifies its own errors; wrap, never re-classify.
		instances, err := m.nicoProvider.ListInstancesCtx(ctx, hall, status)
		if err != nil {
			return nil, fmt.Errorf("list claimed nodes for data hall %q: %w", hall, err)
		}
		for _, instance := range instances {
			if instance == nil {
				m.logger.Warn("screentest: skipped a null instance in the NICo listing", "data_hall", hall)
				continue
			}
			claim := projectClaimedNode(instance, hall)
			// No claim labels at all means the instance is not screening's
			// (e.g. an ordinary break-fix repair instance in the same VPC):
			// skip quietly. Partial labels mean a broken claim and stay loud.
			if claim.ExternalValidationRequestID == "" && claim.ExternalValidationHoldID == "" {
				m.logger.Debug("screentest: ignored a claimed instance with no claim labels",
					"data_hall", hall, "instance_id", claim.InstanceID, "serial", claim.Serial)
				continue
			}
			if reason := claim.unusableReason(requireReady); reason != "" {
				m.logger.Warn("screentest: skipped a claimed instance screening cannot use",
					"reason", reason, "data_hall", hall, "instance_id", claim.InstanceID, "serial", claim.Serial)
				continue
			}
			claimed = append(claimed, claim)
		}
	}
	resolved, err := m.resolveClaimedNodeHostnames(ctx, claimed)
	if err != nil {
		return nil, err
	}
	return m.dropDuplicateClaims(resolved), nil
}

// resolveClaimedNodeHostnames joins each claim to the node registry by serial and
// fills Hostname from the registry row — the registry is the only hostname
// source, so registry(hostname).serial == claim.Serial holds by construction.
// A serial with no current row is dropped with a warning.
func (m *Module) resolveClaimedNodeHostnames(ctx context.Context, claims []ClaimedNode) ([]ClaimedNode, error) {
	if m.nodeRegistryProvider == nil {
		return nil, invalidNodeSelectionError("claimed-node selection requires the node registry, which is not available in this deployment")
	}
	if len(claims) == 0 {
		return claims, nil
	}
	serials := make([]string, 0, len(claims))
	for _, claim := range claims {
		serials = append(serials, claim.Serial)
	}
	// One row past the input count, like the category fetch: the registry
	// dedupes to one current row per serial today, but that invariant lives
	// in another module, so detect a second row rather than silently
	// truncating the join.
	result, err := m.nodeRegistryProvider.ListNodesWithFiltersCtx(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactDatacenterNodeIDsFilter: serials,
		SyncStatus:                   noderegistry.SyncStatusCurrent,
		Page:                         1,
		PageSize:                     len(serials) + 1,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve claimed-node hostnames from the node registry: %w", err)
	}
	if len(result.Nodes) > len(serials) {
		return nil, fmt.Errorf("node registry returned more current rows than claimed serials (%d > %d); the one-current-row-per-serial invariant is broken", len(result.Nodes), len(serials))
	}
	hostnameBySerial := make(map[string]string, len(result.Nodes))
	for _, row := range result.Nodes {
		hostnameBySerial[row.DatacenterNodeID] = row.Hostname
	}
	resolved := make([]ClaimedNode, 0, len(claims))
	for _, claim := range claims {
		hostname, ok := hostnameBySerial[claim.Serial]
		if !ok {
			m.logger.Warn("screentest: skipped a claimed instance whose serial has no current node registry row",
				"serial", claim.Serial, "instance_id", claim.InstanceID, "data_hall", claim.DataHall)
			continue
		}
		claim.Hostname = hostname
		resolved = append(resolved, claim)
	}
	return resolved, nil
}

// dropDuplicateClaims removes every claim behind a hostname or serial that
// two claims share, warning with all parties. Hostnames come from the
// registry, so a shared hostname means the registry maps two current serials
// to one name (e.g. around a hardware swap); a shared serial means NICo
// reports two instances on one machine. Either way the identity is ambiguous
// and launching by it could test, or record results against, the wrong
// machine, so no consumer of the listing ever sees it.
func (m *Module) dropDuplicateClaims(claims []ClaimedNode) []ClaimedNode {
	byHostname := make(map[string]int, len(claims))
	bySerial := make(map[string]int, len(claims))
	for _, claim := range claims {
		byHostname[claim.Hostname]++
		bySerial[claim.Serial]++
	}
	unique := make([]ClaimedNode, 0, len(claims))
	for _, claim := range claims {
		switch {
		case byHostname[claim.Hostname] > 1:
			m.logger.Warn("screentest: dropped a claimed instance sharing its registry hostname with another; the name is ambiguous to launch by",
				"hostname", claim.Hostname, "serial", claim.Serial, "instance_id", claim.InstanceID)
		case bySerial[claim.Serial] > 1:
			m.logger.Warn("screentest: dropped a claimed instance sharing its serial with another; one serial is one machine",
				"hostname", claim.Hostname, "serial", claim.Serial, "instance_id", claim.InstanceID)
		default:
			unique = append(unique, claim)
		}
	}
	return unique
}

// fetchCandidateNodesByDataHall selects every node currently claimed into
// the hall, hostnames resolved from the node registry by serial.
func (sta *screentestActivities) fetchCandidateNodesByDataHall(ctx context.Context, nodeSelection *NodeSelectionConfig) (*fetchCandidateNodesResult, error) {
	claimed, err := sta.module.getClaimedNodes(ctx, nodeSelection.DataHall, nico.InstanceStatusReady)
	if err != nil {
		return nil, err
	}
	if len(claimed) > nodeSelectionPageSize {
		return nil, invalidNodeSelectionError("data hall %q has %d claimed nodes, more than the maximum of %d",
			nodeSelection.DataHall, len(claimed), nodeSelectionPageSize)
	}
	hostnames := make([]string, 0, len(claimed))
	for _, claim := range claimed {
		hostnames = append(hostnames, claim.Hostname)
	}
	sta.module.logger.Info("screentest: selected a data hall's claimed nodes",
		"data_hall", nodeSelection.DataHall, "selected", len(hostnames))
	return &fetchCandidateNodesResult{Nodes: hostnames}, nil
}

// resolveExplicitNodesFromClaims matches named hostnames against the claimed
// set across every hall. Any unclaimed name fails the whole selection rather
// than silently testing a subset.
func (sta *screentestActivities) resolveExplicitNodesFromClaims(ctx context.Context, nodeSelection *NodeSelectionConfig) (*fetchCandidateNodesResult, error) {
	claimed, err := sta.module.getClaimedNodes(ctx, "", nico.InstanceStatusReady)
	if err != nil {
		return nil, err
	}
	claimedHostnames := make(map[string]struct{}, len(claimed))
	for _, claim := range claimed {
		claimedHostnames[claim.Hostname] = struct{}{}
	}
	seen := make(map[string]struct{}, len(nodeSelection.ExplicitNodes))
	hostnames := make([]string, 0, len(nodeSelection.ExplicitNodes))
	var missing []string
	for _, hostname := range nodeSelection.ExplicitNodes {
		if _, ok := seen[hostname]; ok {
			continue
		}
		seen[hostname] = struct{}{}
		if _, ok := claimedHostnames[hostname]; !ok {
			missing = append(missing, hostname)
			continue
		}
		hostnames = append(hostnames, hostname)
	}
	if len(missing) > 0 {
		return nil, invalidNodeSelectionError("node selection contains nodes not in the validated claimed set for screening (never claimed, or dropped as invalid or ambiguous; details in service warnings): %s", formatHostnameList(missing))
	}
	sta.module.logger.Info("screentest: resolved explicit nodes from the claimed set",
		"claimed", len(claimed), "selected", len(hostnames))
	return &fetchCandidateNodesResult{Nodes: hostnames}, nil
}

// ListClaimedNodesArgs names the data hall whose claimed nodes to list; empty
// sweeps every configured hall. Status narrows the listing: Ready also
// requires a dialable overlay IP, empty keeps every status for consumers that
// classify nodes mid-repair or still converging.
type ListClaimedNodesArgs struct {
	DataHall string `json:"data_hall,omitempty"`
	Status   string `json:"status,omitempty"`
}

// ListClaimedNodesResult carries the claimed nodes screening may use.
type ListClaimedNodesResult struct {
	Nodes []ClaimedNode `json:"nodes,omitempty"`
	Count int           `json:"count"`
}

func (n *ClaimedNode) Attrs() scriptrt.StarDict {
	overlayIP := ""
	if n.OverlayIP.IsValid() {
		overlayIP = n.OverlayIP.String()
	}
	return scriptrt.StarDict{
		"serial":                         scriptrt.MakeStarValue("Hardware serial number (node registry join key)", n.Serial),
		"machine_id":                     scriptrt.MakeStarValue("NICo machine ID", n.MachineID),
		"instance_id":                    scriptrt.MakeStarValue("NICo instance UUID", n.InstanceID),
		"overlay_ip":                     scriptrt.MakeStarValue("Overlay IP the machine is reachable on while claimed", overlayIP),
		"status":                         scriptrt.MakeStarValue("NICo instance status (Ready unless the listing was called with an empty status filter)", n.Status),
		"hostname":                       scriptrt.MakeStarValue("Hostname from the node registry row for this serial", n.Hostname),
		"external_validation_request_id": scriptrt.MakeStarValue("External-validation request ID from the claim workflow's label", n.ExternalValidationRequestID),
		"external_validation_hold_id":    scriptrt.MakeStarValue("External-validation hold ID from the claim workflow's label", n.ExternalValidationHoldID),
		"data_hall":                      scriptrt.MakeStarValue("Source data hall label", n.DataHall),
	}
}

func (r *ListClaimedNodesResult) Attrs() scriptrt.StarDict {
	nodes := make([]interface{}, len(r.Nodes))
	for i := range r.Nodes {
		nodes[i] = &r.Nodes[i]
	}
	return scriptrt.StarDict{
		"nodes": scriptrt.MakeStarValue("Claimed nodes screening may use (validated, registry-resolved hostnames; Ready only under the default status filter)", nodes),
		"count": scriptrt.MakeStarValue("Number of claimed nodes returned", r.Count),
	}
}

// listClaimedNodes backs the screentest.list_claimed_nodes binding: the
// validated claimed-node listing, for the screening pipeline to map selected
// hostnames to overlay IPs (and serials) at connect time.
func (sta *screentestActivities) listClaimedNodes(ctx context.Context, args ListClaimedNodesArgs) (*ListClaimedNodesResult, error) {
	nodes, err := sta.module.getClaimedNodes(ctx, args.DataHall, args.Status)
	if err != nil {
		return nil, err
	}
	return &ListClaimedNodesResult{Nodes: nodes, Count: len(nodes)}, nil
}

// ListClaimedNodes is the workflow-side entry to the validated claimed-node
// listing, for Go consumers (e.g. the touchless pipeline's NICo wrappers). It
// runs the same activity as the Starlark binding.
func (m *Module) ListClaimedNodes(ctx workflow.Context, dataHall, status string) ([]ClaimedNode, error) {
	result, err := m.listClaimedNodesFn(ctx, ListClaimedNodesArgs{DataHall: dataHall, Status: status}).Get(ctx)
	if err != nil {
		return nil, fmt.Errorf("list_claimed_nodes activity failed: %w", err)
	}
	return result.Nodes, nil
}
