// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// touchlessSpecShape resolves the spec the touchless scope ticks with, on the
// tenant's touchless platform, exactly as a tick loads it; registered is false
// while no tick has registered one, which is always so on a tenant with no
// touchless module, so that case reads nothing
func (m *Module) touchlessSpecShape(ctx context.Context) (touchless.SpecShape, bool, error) {
	if m.touchlessPlatform == "" {
		return touchless.SpecShape{}, false, nil
	}
	encoded, err := pipeline.ReadRegisteredSpec(ctx, m.pool, pipeline.TouchlessPipelineScope())
	if err != nil || encoded == nil {
		return touchless.SpecShape{}, false, err
	}
	shape, err := touchless.ResolveRegisteredSpec(encoded, m.touchlessPlatform)
	if err != nil {
		return touchless.SpecShape{}, false, fmt.Errorf("resolve touchless pipeline spec: %w", err)
	}
	return shape, true, nil
}

// setTouchlessPlatform records the platform the tenant's touchless module is
// configured for, once at tenant load, so the pipeline page parses the spec
// exactly as the tenant's ticks do
func (m *Module) setTouchlessPlatform(platform string) {
	m.touchlessPlatform = platform
}

// handleTouchlessPipelineOverview answers null while no spec is registered,
// like the state summary's unregistered answer: cycle time starts at the
// spec's first phase, and there is no spec to name it
func (m *Module) handleTouchlessPipelineOverview(w http.ResponseWriter, r *http.Request) {
	shape, registered, err := m.touchlessSpecShape(r.Context())
	if err != nil {
		m.logger.Error("read touchless pipeline spec", "err", err)
		http.Error(w, "failed to read pipeline spec", http.StatusInternalServerError)
		return
	}
	var stats *pipeline.PipelineOverviewStats
	if registered {
		stats, err = pipeline.GetPipelineOverviewStats(r.Context(), m.pool, pipeline.GetPipelineOverviewStatsArgs{
			Scope:     pipeline.TouchlessPipelineScope(),
			Now:       time.Now().UTC(),
			Placement: shape.Placement,
			// the resolved phases are in walk order, so the first is the entry
			EntryPhase: shape.Phases[0].Name,
		})
		if err != nil {
			m.logger.Error("get pipeline overview stats", "err", err)
			http.Error(w, "failed to fetch overview stats", http.StatusInternalServerError)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(stats); err != nil {
		m.logger.Error("encode touchless pipeline overview response", "err", err)
	}
}

func (m *Module) handleTouchlessPipelineGraph(w http.ResponseWriter, r *http.Request) {
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/screen_test_touchless_pipeline.html", w, htmlutil.MapPage{
		"Title": "Touchless Pipeline",
	})
}

type touchlessPipelineStateSummaryResponse struct {
	// TouchlessConfigured is false on a tenant with no touchless module, where
	// no tick can ever register a spec
	TouchlessConfigured bool `json:"touchlessConfigured"`
	// SpecRegistered is false while no tick has registered the scope's spec;
	// the page then has no topology to draw and every other field is empty
	SpecRegistered bool `json:"specRegistered"`
	// Pipeline is the registered spec's name, which a tick requires to be the
	// pipeline's registry name: the log links select it, or the log lands on
	// the first registered pipeline
	Pipeline string `json:"pipeline"`
	// touchlessTopology is embedded so its fields stay flat in the JSON
	touchlessTopology
	PhaseMetrics   []touchlessPhaseMetrics   `json:"phaseMetrics"`
	HandoffMetrics []touchlessHandoffMetrics `json:"handoffMetrics"`
	UpdatedAt      string                    `json:"updatedAt"`
}

type touchlessPhaseNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Role  string `json:"role"`
	// Binding is the role's role_bindings value: a reservation on slurm, a
	// node label value on kubernetes, a data hall on nico
	Binding string `json:"binding,omitempty"`
	Order   int    `json:"order"`
}

// touchlessTopology is the spec-derived half of the state summary: what the
// page draws, before any counts are attached
type touchlessTopology struct {
	Phases   []touchlessPhaseNode   `json:"phases"`
	Edges    []touchlessPhaseEdge   `json:"edges"`
	Handoffs []touchlessHandoffNode `json:"handoffs"`
}

// emptyTouchlessTopology has empty lists, not nil ones: the page ranges every list
func emptyTouchlessTopology() touchlessTopology {
	return touchlessTopology{Phases: []touchlessPhaseNode{}, Edges: []touchlessPhaseEdge{}, Handoffs: []touchlessHandoffNode{}}
}

// touchlessPhaseEdge is a phase's on_pass edge; Relationship is its via, upper-cased
type touchlessPhaseEdge struct {
	ID           string `json:"id"`
	FromPhaseID  string `json:"fromPhaseId"`
	ToPhaseID    string `json:"toPhaseId"`
	Relationship string `json:"relationship"`
}

// touchlessHandoffNode is one spec role. SourcePhaseIDs are the phases that
// route nodes there: graduating phases for a graduation target, on_fail
// phases for a failure role
type touchlessHandoffNode struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Class is the touchless parser's role class
	Class string `json:"class"`
	// Binding is the role's role_bindings value, empty on a release role
	Binding string `json:"binding,omitempty"`
	// Release roles bind no placement; delivery clears the node's placements
	Release        bool     `json:"release,omitempty"`
	WaitSeconds    int64    `json:"waitSeconds,omitempty"`
	SourcePhaseIDs []string `json:"sourcePhaseIds"`
}

type touchlessPhaseMetrics struct {
	PhaseID           string   `json:"phaseId"`
	AvgRunningSeconds float64  `json:"avgRunningSeconds"`
	ReadyNodeIds      []string `json:"readyNodeIds"`
	RunningNodeIds    []string `json:"runningNodeIds"`
	FailedNodeIds     []string `json:"failedNodeIds"`
	ErroredNodeIds    []string `json:"erroredNodeIds"`
	SkippedNodeIds    []string `json:"skippedNodeIds"`
}

type touchlessHandoffMetrics struct {
	HandoffID string   `json:"handoffId"`
	Count     int64    `json:"count"`
	NodeIds   []string `json:"nodeIds"`
}

type touchlessPipelineNodeRef struct {
	hostname         string
	datacenterNodeID string
}

func (m *Module) handleTouchlessPipelineStateSummary(w http.ResponseWriter, r *http.Request) {
	scope := pipeline.TouchlessPipelineScope()
	shape, registered, err := m.touchlessSpecShape(r.Context())
	if err != nil {
		m.logger.Error("read touchless pipeline spec", "err", err)
		http.Error(w, "failed to read pipeline spec", http.StatusInternalServerError)
		return
	}
	if !registered {
		writeTouchlessPipelineStateSummary(w, m, touchlessPipelineStateSummaryResponse{
			TouchlessConfigured: m.touchlessPlatform != "",
			touchlessTopology:   emptyTouchlessTopology(),
			PhaseMetrics:        []touchlessPhaseMetrics{},
			HandoffMetrics:      []touchlessHandoffMetrics{},
			UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
		})
		return
	}

	placement := shape.Placement
	phaseInfo, err := pipeline.GetPhaseActivityInfo(r.Context(), m.pool, scope, placement)
	if err != nil {
		m.logger.Error("get phase activity info", "err", err)
		http.Error(w, "failed to fetch phase metrics", http.StatusInternalServerError)
		return
	}
	handoffInfo, err := pipeline.GetHandoffStateInfo(r.Context(), m.pool, touchlessHandoffReads(scope, shape, placement))
	if err != nil {
		m.logger.Error("get handoff state info", "err", err)
		http.Error(w, "failed to fetch handoff metrics", http.StatusInternalServerError)
		return
	}

	nodeRefs, err := collectTouchlessPipelineNodeRefs(phaseInfo, handoffInfo)
	if err != nil {
		m.logger.Error("collect touchless pipeline node refs", "err", err)
		http.Error(w, "failed to fetch pipeline metrics", http.StatusInternalServerError)
		return
	}
	liveNodeRefs, err := m.liveTouchlessPipelineNodeRefs(r.Context(), nodeRefs)
	if err != nil {
		m.logger.Error("filter touchless pipeline live inventory", "err", err)
		http.Error(w, "failed to fetch live inventory", http.StatusInternalServerError)
		return
	}
	phaseMetrics, handoffMetrics, unmatched, err := touchlessStateMetrics(shape, phaseInfo, handoffInfo, liveNodeRefs)
	if err != nil {
		m.logger.Error("attribute touchless pipeline nodes", "err", err)
		http.Error(w, "failed to fetch pipeline metrics", http.StatusInternalServerError)
		return
	}
	// these nodes show nowhere on the page, so the log is their only trace
	for _, info := range unmatched {
		m.logger.Warn("touchless handoff row matches no drawn box", "transition", info.TransitionType, "binding", info.ToReservation, "nodes", len(info.Hostnames))
	}

	writeTouchlessPipelineStateSummary(w, m, touchlessPipelineStateSummaryResponse{
		TouchlessConfigured: true,
		SpecRegistered:      true,
		Pipeline:            shape.Name,
		touchlessTopology:   touchlessTopologyOf(shape),
		PhaseMetrics:        phaseMetrics,
		HandoffMetrics:      handoffMetrics,
		UpdatedAt:           time.Now().UTC().Format(time.RFC3339),
	})
}

func writeTouchlessPipelineStateSummary(w http.ResponseWriter, m *Module, resp touchlessPipelineStateSummaryResponse) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		m.logger.Error("encode touchless pipeline response", "err", err)
	}
}

// touchlessHandoffReads is the read that counts the drawn handoff roles.
// Testing roles are no handoff: their nodes are counted by phase
func touchlessHandoffReads(scope pipeline.PipelineScope, shape touchless.SpecShape, placement pipeline.Placement) pipeline.GetHandoffStateInfoArgs {
	args := pipeline.GetHandoffStateInfoArgs{Scope: scope, Placement: placement}
	for _, role := range touchlessDrawnRoles(shape) {
		transition, delivers := touchless.DeliveryTransition(role.Class)
		switch {
		case !delivers:
		case role.Release:
			args.ReleaseTransitions = append(args.ReleaseTransitions, transition)
		default:
			args.Bindings = append(args.Bindings, role.Binding)
		}
	}
	// every failure role's binding, drawn or holding: the destination's owner
	// may move a routed node on to a holding role while it repairs it
	for _, role := range shape.Roles {
		failure := role.Class == touchless.RoleClassAwaitedFailure || role.Class == touchless.RoleClassUnhealthyFailure
		if failure && !role.Release && role.Binding != "" {
			args.FailureBindings = append(args.FailureBindings, role.Binding)
		}
	}
	return args
}

// touchlessStateMetrics attributes the live nodes the reads returned to the
// drawn phases and handoff boxes. A handoff row names the transition and the
// binding its nodes were delivered to, or for a release role only the
// transition. Roles sharing a binding and a transition share one box, so a row
// counts there once; release roles sharing a transition each show the same
// nodes. A row no drawn box matches counts nowhere, so it is returned for the
// caller to report
func touchlessStateMetrics(shape touchless.SpecShape, phaseInfo []pipeline.PhaseActivityInfo, handoffInfo []pipeline.HandoffStateInfo, live map[touchlessPipelineNodeRef]struct{}) ([]touchlessPhaseMetrics, []touchlessHandoffMetrics, []pipeline.HandoffStateInfo, error) {
	phaseMetrics := make([]touchlessPhaseMetrics, 0, len(phaseInfo))
	for _, c := range phaseInfo {
		metrics := touchlessPhaseMetrics{PhaseID: string(c.Phase)}
		for _, bucket := range []struct {
			into                         *[]string
			hostnames, datacenterNodeIDs []string
		}{
			{&metrics.ReadyNodeIds, c.ReadyHostnames, c.ReadyDatacenterNodeIDs},
			{&metrics.RunningNodeIds, c.RunningHostnames, c.RunningDatacenterNodeIDs},
			{&metrics.FailedNodeIds, c.FailedHostnames, c.FailedDatacenterNodeIDs},
			{&metrics.ErroredNodeIds, c.ErroredHostnames, c.ErroredDatacenterNodeIDs},
			{&metrics.SkippedNodeIds, c.SkippedHostnames, c.SkippedDatacenterNodeIDs},
		} {
			filtered, err := filterTouchlessHostnamesByLiveInventory(bucket.hostnames, bucket.datacenterNodeIDs, live)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("phase %s: %w", c.Phase, err)
			}
			*bucket.into = filtered
		}
		if len(metrics.RunningNodeIds) > 0 {
			metrics.AvgRunningSeconds = c.AvgRunningSeconds
		}
		phaseMetrics = append(phaseMetrics, metrics)
	}

	handoffs := touchlessHandoffNodes(shape)
	hostnamesByHandoff := map[string][]string{}
	var unmatched []pipeline.HandoffStateInfo
	for _, info := range handoffInfo {
		recorded := touchlessDelivery{transition: info.TransitionType, binding: info.ToReservation}
		var matched []string
		for _, handoff := range handoffs {
			if delivery, delivers := touchlessDeliveryTo(handoff.Class, handoff.Binding); delivers && delivery == recorded {
				matched = append(matched, handoff.ID)
			}
		}
		if len(matched) == 0 {
			unmatched = append(unmatched, info)
			continue
		}
		hostnames, err := filterTouchlessHostnamesByLiveInventory(info.Hostnames, info.DatacenterNodeIDs, live)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("handoff %s: %w", matched[0], err)
		}
		for _, handoffID := range matched {
			// a handoff whose every node left the inventory still reports an
			// empty list, not null: the page ranges it
			if hostnamesByHandoff[handoffID] == nil {
				hostnamesByHandoff[handoffID] = []string{}
			}
			hostnamesByHandoff[handoffID] = append(hostnamesByHandoff[handoffID], hostnames...)
		}
	}
	handoffMetrics := make([]touchlessHandoffMetrics, 0, len(hostnamesByHandoff))
	for _, handoffID := range slices.Sorted(maps.Keys(hostnamesByHandoff)) {
		hostnames := hostnamesByHandoff[handoffID]
		slices.Sort(hostnames)
		handoffMetrics = append(handoffMetrics, touchlessHandoffMetrics{HandoffID: handoffID, Count: int64(len(hostnames)), NodeIds: hostnames})
	}
	return phaseMetrics, handoffMetrics, unmatched, nil
}

func collectTouchlessPipelineNodeRefs(phaseInfo []pipeline.PhaseActivityInfo, handoffInfo []pipeline.HandoffStateInfo) ([]touchlessPipelineNodeRef, error) {
	refs := make([]touchlessPipelineNodeRef, 0)
	var err error
	for _, info := range phaseInfo {
		refs, err = appendTouchlessNodeRefs(refs, info.ReadyHostnames, info.ReadyDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s ready nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.RunningHostnames, info.RunningDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s running nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.FailedHostnames, info.FailedDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s failed nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.ErroredHostnames, info.ErroredDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s errored nodes: %w", info.Phase, err)
		}
		refs, err = appendTouchlessNodeRefs(refs, info.SkippedHostnames, info.SkippedDatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("phase %s skipped nodes: %w", info.Phase, err)
		}
	}
	for _, info := range handoffInfo {
		refs, err = appendTouchlessNodeRefs(refs, info.Hostnames, info.DatacenterNodeIDs)
		if err != nil {
			return nil, fmt.Errorf("handoff nodes delivered by %s to %q: %w", info.TransitionType, info.ToReservation, err)
		}
	}
	return refs, nil
}

func appendTouchlessNodeRefs(refs []touchlessPipelineNodeRef, hostnames, datacenterNodeIDs []string) ([]touchlessPipelineNodeRef, error) {
	if len(hostnames) != len(datacenterNodeIDs) {
		return nil, fmt.Errorf("hostname count %d does not match datacenter node ID count %d", len(hostnames), len(datacenterNodeIDs))
	}
	for i, hostname := range hostnames {
		if hostname == "" || datacenterNodeIDs[i] == "" {
			continue
		}
		refs = append(refs, touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: datacenterNodeIDs[i]})
	}
	return refs, nil
}

func (m *Module) liveTouchlessPipelineNodeRefs(ctx context.Context, refs []touchlessPipelineNodeRef) (map[touchlessPipelineNodeRef]struct{}, error) {
	liveRefs := make(map[touchlessPipelineNodeRef]struct{})
	if len(refs) == 0 {
		return liveRefs, nil
	}
	if m.nodeRegistryProvider == nil {
		return nil, fmt.Errorf("node registry provider is not configured")
	}

	hostnames := uniqueTouchlessHostnames(refs)
	registryRefs, err := m.touchlessNodeRegistryRefs(ctx, hostnames)
	if err != nil {
		return nil, err
	}

	for _, ref := range refs {
		if _, ok := registryRefs[ref]; !ok {
			continue
		}
		liveRefs[ref] = struct{}{}
	}
	return liveRefs, nil
}

func (m *Module) touchlessNodeRegistryRefs(ctx context.Context, hostnames []string) (map[touchlessPipelineNodeRef]struct{}, error) {
	// Node Registry sync can briefly mark known nodes stale before the new current
	// rows land, so this intentionally does not filter by sync status. Hostname reuse
	// is still guarded by the datacenter_node_id match below. The page size is
	// unbounded for the same reason as in resolveDatacenterNodeIDsForHistory: this
	// query's cost is per call, not per row returned.
	result, err := m.nodeRegistryProvider.ListNodesWithFiltersCtx(ctx, noderegistry.ListNodesWithFiltersArgs{
		ExactHostnamesFilter: hostnames,
		Page:                 1,
		PageSize:             math.MaxInt32,
	})
	if err != nil {
		return nil, fmt.Errorf("list node registry nodes for touchless pipeline: %w", err)
	}
	if result == nil {
		return nil, fmt.Errorf("list node registry nodes for touchless pipeline returned nil result")
	}

	selected := make(map[string]*noderegistry.DatacenterNode, len(hostnames))
	for _, node := range result.Nodes {
		if node == nil || node.Hostname == "" || node.DatacenterNodeID == "" {
			continue
		}
		if existing := selected[node.Hostname]; existing != nil && !preferNodeForHistory(node, existing) {
			continue
		}
		selected[node.Hostname] = node
	}

	refs := make(map[touchlessPipelineNodeRef]struct{}, len(selected))
	for _, node := range selected {
		refs[touchlessPipelineNodeRef{hostname: node.Hostname, datacenterNodeID: node.DatacenterNodeID}] = struct{}{}
	}
	return refs, nil
}

func uniqueTouchlessHostnames(refs []touchlessPipelineNodeRef) []string {
	seen := make(map[string]struct{}, len(refs))
	hostnames := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.hostname == "" {
			continue
		}
		if _, ok := seen[ref.hostname]; ok {
			continue
		}
		seen[ref.hostname] = struct{}{}
		hostnames = append(hostnames, ref.hostname)
	}
	sort.Strings(hostnames)
	return hostnames
}

func filterTouchlessHostnamesByLiveInventory(hostnames, datacenterNodeIDs []string, liveRefs map[touchlessPipelineNodeRef]struct{}) ([]string, error) {
	if len(hostnames) != len(datacenterNodeIDs) {
		return nil, fmt.Errorf("hostname count %d does not match datacenter node ID count %d", len(hostnames), len(datacenterNodeIDs))
	}

	filtered := make([]string, 0, len(hostnames))
	for i, hostname := range hostnames {
		ref := touchlessPipelineNodeRef{hostname: hostname, datacenterNodeID: datacenterNodeIDs[i]}
		if _, ok := liveRefs[ref]; !ok {
			continue
		}
		filtered = append(filtered, hostname)
	}
	return filtered, nil
}
