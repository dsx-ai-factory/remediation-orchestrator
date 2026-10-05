// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

type bulkDrainCall struct {
	nodeIDs     []string
	reason      string
	waitForSync bool
}

type TestNodeProvider struct {
	topologyEnabled      bool
	nodes                map[string]*slurm.Node
	topology             *topology.Topology
	recentDrainEvents    map[string][]*slurm.DrainEvent
	reservationConflicts map[string][]string
	reservationErrors    map[string]error
	getNodeByKeyCalls    []string
	bulkDrainCalls       []bulkDrainCall
	bulkDrainErr         error
	scontrolNodeCalls    int
	scontrolNodeErr      error
	timeZoneCalls        int
	timeZoneErr          error
	queriedNodes         []string
	drainNodeCalls       []string
}

func (t *TestNodeProvider) TopologyEnabled() bool {
	return t.topologyEnabled
}

func (t *TestNodeProvider) GetNodeByKey(ctx workflow.Context, nodeID string, waitForSync bool) (*slurm.Node, error) {
	t.getNodeByKeyCalls = append(t.getNodeByKeyCalls, nodeID)
	node, ok := t.nodes[nodeID]
	if !ok {
		return nil, fmt.Errorf("node not found")
	}
	return node, nil
}

func (t *TestNodeProvider) GetRecentDrainEvents(ctx workflow.Context, nodeID string, start time.Time, end time.Time, limit int) ([]*slurm.DrainEvent, error) {
	events, ok := t.recentDrainEvents[nodeID]
	if !ok {
		return []*slurm.DrainEvent{}, nil
	}
	// Approximate the window filter on StartTime so tests that stage drain events at specific
	// offsets exercise the window-bounds logic in the guard. This is NOT sacctmgr's semantics:
	// sacctmgr matches on overlap and returns an event that started before the window and has not
	// ended, which this drops. Do not stage a still-open drain here and expect production behavior.
	filtered := []*slurm.DrainEvent{}
	for _, event := range events {
		if !start.IsZero() && event.StartTime.Before(start) {
			continue
		}
		if !end.IsZero() && event.StartTime.After(end) {
			continue
		}
		filtered = append(filtered, event)
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, nil
}

func (t *TestNodeProvider) DrainNode(ctx workflow.Context, nodeID, reason string, waitForSync bool) error {
	t.drainNodeCalls = append(t.drainNodeCalls, nodeID)
	return nil
}

func (t *TestNodeProvider) BulkDrain(ctx workflow.Context, nodeIDs []string, reason string, waitForSync bool) error {
	t.bulkDrainCalls = append(t.bulkDrainCalls, bulkDrainCall{
		nodeIDs:     append([]string(nil), nodeIDs...),
		reason:      reason,
		waitForSync: waitForSync,
	})
	return t.bulkDrainErr
}

func (t *TestNodeProvider) AddNodeToReservation(ctx workflow.Context, nodeID, reservation string, waitForSync bool) error {
	return nil
}

func (t *TestNodeProvider) GetNodeReservationConflicts(ctx workflow.Context, nodeID, reservationName string) ([]string, error) {
	nodeID = strings.ToLower(nodeID)
	if err := t.reservationErrors[nodeID]; err != nil {
		return nil, err
	}
	return t.reservationConflicts[nodeID], nil
}

func (t *TestNodeProvider) GetScontrolNode(ctx workflow.Context, waitForSync bool) (*noderegistry.DatacenterNode, error) {
	t.scontrolNodeCalls++
	if t.scontrolNodeErr != nil {
		return nil, t.scontrolNodeErr
	}
	return &noderegistry.DatacenterNode{DatacenterNodeID: "scontrol-node-id"}, nil
}

func (t *TestNodeProvider) NodeTimeZone(ctx workflow.Context, node *noderegistry.DatacenterNode) (*time.Location, error) {
	t.timeZoneCalls++
	if t.timeZoneErr != nil {
		return nil, t.timeZoneErr
	}
	return time.UTC, nil
}

func (t *TestNodeProvider) GetRecentDrainEventsVia(ctx workflow.Context, node *noderegistry.DatacenterNode, timeZone *time.Location, nodeID string, start time.Time, end time.Time, limit int) ([]*slurm.DrainEvent, error) {
	t.queriedNodes = append(t.queriedNodes, nodeID)
	return t.GetRecentDrainEvents(ctx, nodeID, start, end, limit)
}

func (t *TestNodeProvider) GetTopology(ctx workflow.Context) (*topology.Topology, error) {
	return t.topology, nil
}

func TestCanonicalFactHostname(t *testing.T) {
	topo := &topology.Topology{Blocks: []*topology.Block{
		topology.NewBlock(0, "block001", "nvl72011-T[01-02]", []string{"nvl72011-T01", "nvl72011-T02"}),
		topology.NewBlock(1, "block002", "node-[Tt]01", []string{"node-T01", "node-t01"}),
	}}

	tests := []struct {
		name     string
		hostname string
		want     string
		wantErr  bool
	}{
		{name: "exact match returns unchanged", hostname: "nvl72011-T01", want: "nvl72011-T01"},
		{name: "lowercase FACT hostname resolves to canonical", hostname: "nvl72011-t01", want: "nvl72011-T01"},
		{name: "ambiguous case-insensitive match is rejected", hostname: "NODE-T01", wantErr: true},
		{name: "hostname not in topology is rejected", hostname: "nvl72011-T99", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := canonicalFactHostname(topo, test.hostname)
			if test.wantErr {
				if err == nil {
					t.Fatalf("canonicalFactHostname() error = nil, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("canonicalFactHostname() error = %v", err)
			}
			if got != test.want {
				t.Fatalf("canonicalFactHostname() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestFactCheckActionHandler(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}

	clusterID := "test-cluster"
	block1 := topology.NewBlock(0, "block001", "nvl72011-T[01-03]", []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"})
	block2 := topology.NewBlock(0, "block002", "nvl72013-T[01-03]", []string{"nvl72013-T01", "nvl72013-T02", "nvl72013-T03"})
	testTopology := &topology.Topology{
		Blocks: []*topology.Block{block1, block2},
	}

	type nodeTriggerCall struct {
		nodeID      string
		drainReason string
	}
	type domainTriggerCall struct {
		clusterID   string
		nodePattern string
		nodes       []string
		drainReason string
	}

	tests := []struct {
		name                     string
		run                      FactCheckRun
		config                   *HandlerConfig
		nodes                    []*slurm.Node
		recentDrainEvents        map[string][]*slurm.DrainEvent
		reservationConflicts     map[string][]string
		reservationErrors        map[string]error
		triggerNodeCallbackErr   error // when set, TriggerNodeCallback returns this error instead of recording the call
		triggerDomainCallbackErr error
		expectedResult           *FactCheckActionHandlerResult
		expectedNodeTriggers     []nodeTriggerCall
		expectedDomainTriggers   []domainTriggerCall
		expectedErrorSubstring   string // when set, result.Errors is expected to contain an error with this substring without failing the workflow
		checkNodeLookupCount     bool
		expectedNodeLookupCount  int
	}{
		{
			name: "drain",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     []string{"nvl72011-T01"},
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01"},
			},
			expectedNodeTriggers: []nodeTriggerCall{
				{nodeID: "nvl72011-T01", drainReason: "[FACT] test-reason"},
			},
		},
		{
			name: "drain-domain uses canonical hostname for lowercase FACT result",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-t01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
		},
		{
			name: "drain-domain already drained by handler",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-2 * time.Hour), EndTime: time.Now().Add(-1 * time.Hour), Reason: "[FACT] HOLD; Domain experienced 6 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f}"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			// The domain drain is not suppressed (shouldActOnDomain only rejects on a prior FACT domain
			// drain, not an [HC] drain). However, T01 is already in DRAIN state, so nodeIsAlreadyActioned
			// excludes it from the trigger nodes list — only T02 and T03 are passed to the entrypoint.
			name: "drain-domain proceeds but skips already-drained nodes",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"DRAIN"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-2 * time.Hour), EndTime: time.Now().Add(-1 * time.Hour), Reason: "[HC] test-reason"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
		},
		{
			// Real fact-checks reason strings embed the failed-node count and list, so two consecutive
			// FACT domain drains on the same block produce different exact strings. The guard must
			// suppress on tag presence, not on equality.
			name: "drain-domain suppressed when prior FACT drain has a different reason string",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] HOLD; Domain experienced 8 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f,g,h}"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-12 * time.Hour), EndTime: time.Time{}, Reason: "[FACT] HOLD; Domain experienced 7 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f,g}"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			// A FACT drain older than the suppression window must not suppress: the original triggering
			// failures have aged out of fact-checks' lookback, so DomainFailureRule is legitimately
			// re-tripping on fresh data.
			name: "drain-domain proceeds when prior FACT drain is older than suppression window",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                      clusterID,
				MaxNodeActionsPerRun:           1,
				MaxDomainActionsPerRun:         1,
				DomainRedrainSuppressionWindow: 72 * time.Hour,
				UseEntrypoints:                 true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-100 * time.Hour), EndTime: time.Now().Add(-99 * time.Hour), Reason: "[FACT] HOLD; Domain experienced 6 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f}"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
		},
		{
			// A prior per-node FACT drain on the action's hostname must not suppress a first-ever
			// domain drain for the block. Per-node FACT drains share the [FACT] tag with domain
			// drains but lack the DomainFailureRule "Domain experienced" marker; only the latter
			// signals "we already drained this block".
			name: "drain-domain proceeds when prior drain is a per-node FACT drain (not a domain drain)",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] HOLD; Domain experienced 6 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f}"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-12 * time.Hour), EndTime: time.Time{}, Reason: "[FACT] XID-31-MMU_ERR_FLT"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] HOLD; Domain experienced 6 >= 6 nodes with job failures; Nodes: {a,b,c,d,e,f}"},
			},
		},
		{
			name: "reserve",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Suggestion: "Standard reserve procedure.", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    []string{"nvl72011-T01"},
				AllNodesActioned: []string{"nvl72011-T01"},
			},
		},
		{
			name: "reserve uses canonical Slurm hostname for lowercase FACT result",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-t01", Action: "reserve", Suggestion: "Standard reserve procedure.", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    []string{"nvl72011-T01"},
				AllNodesActioned: []string{"nvl72011-T01"},
			},
		},
		{
			name: "reserve without a reservation name is skipped",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Suggestion: "Standard reserve procedure."},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
			checkNodeLookupCount:    true,
			expectedNodeLookupCount: 0,
		},
		{
			name: "reserve skips node with an overlapping future reservation",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Suggestion: "Standard reserve procedure.", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			reservationConflicts: map[string][]string{
				"nvl72011-t01": {"sla_res_nemotron_sw_pre"},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "reserve conflict lookup error skips only that node",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Reservation: "test-reservation"},
					{Hostname: "nvl72011-T02", Action: "reserve", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   2,
				MaxDomainActionsPerRun: 1,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
			},
			reservationErrors: map[string]error{
				"nvl72011-t01": fmt.Errorf("reservation not found"),
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesReserved:    []string{"nvl72011-T02"},
				AllNodesActioned: []string{"nvl72011-T02"},
			},
		},
		{
			name: "node already drained",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"DRAIN"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "lowercase node covered by drain-domain is excluded from node trigger",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
					{Hostname: "nvl72011-t03", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
		},
		{
			name: "node checks stop after reaching the per-run cap",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Reservation: "test-reservation"},
					{Hostname: "nvl72011-T02", Action: "reserve", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesReserved:    []string{"nvl72011-T01"},
				AllNodesActioned: []string{"nvl72011-T01"},
			},
			checkNodeLookupCount:    true,
			expectedNodeLookupCount: 1,
		},
		{
			name: "node in reservation matching ignore prefix is skipped",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                 clusterID,
				MaxNodeActionsPerRun:      1,
				MaxDomainActionsPerRun:    1,
				UseEntrypoints:            true,
				ReservationIgnorePrefixes: []string{"oos_"},
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"oos_debug_001"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "node in reservation not matching any prefix is acted on",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "reserve", Suggestion: "Standard reserve procedure.", Reservation: "test-reservation"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                 clusterID,
				MaxNodeActionsPerRun:      1,
				MaxDomainActionsPerRun:    1,
				UseEntrypoints:            true,
				ReservationIgnorePrefixes: []string{"oos_"},
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"sla_res_production"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    []string{"nvl72011-T01"},
				AllNodesActioned: []string{"nvl72011-T01"},
			},
		},
		{
			name: "node with reservation is acted on when no ignore prefixes configured",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"some-reservation"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     []string{"nvl72011-T01"},
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01"},
			},
			expectedNodeTriggers: []nodeTriggerCall{
				{nodeID: "nvl72011-T01", drainReason: "[FACT] test-reason"},
			},
		},
		{
			name: "node with multiple reservations skipped when one matches prefix",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                 clusterID,
				MaxNodeActionsPerRun:      1,
				MaxDomainActionsPerRun:    1,
				UseEntrypoints:            true,
				ReservationIgnorePrefixes: []string{"oos_"},
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"benign_res", "oos_repair"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "node with multiple ignore prefixes matches second prefix",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                 clusterID,
				MaxNodeActionsPerRun:      1,
				MaxDomainActionsPerRun:    1,
				UseEntrypoints:            true,
				ReservationIgnorePrefixes: []string{"oos_", "critical_"},
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"critical_maintenance"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			// nodeIsAlreadyActioned (including the ignored-reservation check) is applied per node
			// before the domain entrypoint is triggered, so T01 in an oos_ reservation is excluded
			// from the trigger nodes list — only T02 and T03 are passed to the entrypoint.
			name: "drain-domain filters nodes with ignored reservation prefix from trigger list",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:                 clusterID,
				MaxNodeActionsPerRun:      1,
				MaxDomainActionsPerRun:    1,
				UseEntrypoints:            true,
				ReservationIgnorePrefixes: []string{"oos_"},
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}, ActiveReservations: []string{"oos_repair"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T02", "nvl72011-T03"},
			},
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
		},
		{
			// All nodes in the block are already DRAIN/DOWN; no actionable nodes remain, so the
			// domain entrypoint must not be triggered at all.
			name: "drain-domain skipped entirely when all nodes already drained",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"DRAIN"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"DOWN"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"DRAIN"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "drain-domain hostname not in topology is skipped",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72999-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "node recently drained",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			recentDrainEvents: map[string][]*slurm.DrainEvent{
				"nvl72011-T01": {
					{StartTime: time.Now().Add(-2 * time.Hour), EndTime: time.Now().Add(-1 * time.Hour), Reason: "test-reason"},
				},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: nil,
			},
		},
		{
			name: "drain: TriggerNodeCallback error is recorded without failing the workflow",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			triggerNodeCallbackErr: fmt.Errorf("trigger failed"),
			expectedNodeTriggers: []nodeTriggerCall{
				{nodeID: "nvl72011-T01", drainReason: "[FACT] test-reason"},
			},
			expectedErrorSubstring: "failed to trigger on_fact_check_drain_node callbacks for nvl72011-T01",
		},
		{
			name: "drain-domain: TriggerDomainCallback error is recorded without failing the workflow",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         true,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			triggerDomainCallbackErr: fmt.Errorf("trigger failed"),
			expectedDomainTriggers: []domainTriggerCall{
				{clusterID: clusterID, nodePattern: "nvl72011-T[01-03]", nodes: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, drainReason: "[FACT] test-reason"},
			},
			expectedErrorSubstring: "failed to trigger on_fact_check_drain_domain callbacks for nvl72011-T[01-03]",
		},
		{
			// Fallback lever verification: flip UseEntrypoints=false and drain actions take the
			// inline path via nodeProvider.DrainNode. No trigger callback is invoked (both
			// expectedNodeTriggers and expectedDomainTriggers remain nil).
			name: "fallback: drain with UseEntrypoints=false skips trigger and uses inline path",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         false,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     []string{"nvl72011-T01"},
				DomainsDrained:   nil,
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01"},
			},
		},
		{
			// Fallback-lever domain: inline path runs handleDrainDomain which filters block nodes via
			// nodeIsAlreadyActioned and drains the survivors in one nodeProvider.BulkDrain call.
			name: "fallback: drain-domain with UseEntrypoints=false uses inline batched path",
			run: FactCheckRun{
				Results: []FactCheckResult{
					{Hostname: "nvl72011-T01", Action: "drain-domain", Suggestion: "Standard drain procedure.", DrainReason: "[FACT] test-reason"},
				},
			},
			config: &HandlerConfig{
				ClusterID:              clusterID,
				MaxNodeActionsPerRun:   1,
				MaxDomainActionsPerRun: 1,
				UseEntrypoints:         false,
			},
			nodes: []*slurm.Node{
				{NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
				{NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
			},
			expectedResult: &FactCheckActionHandlerResult{
				NodesDrained:     nil,
				DomainsDrained:   []string{"nvl72011-T[01-03]"},
				NodesReserved:    nil,
				AllNodesActioned: []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			nodeProvider := &TestNodeProvider{topologyEnabled: true}
			nodeProvider.topology = testTopology
			nodeProvider.nodes = make(map[string]*slurm.Node)
			nodeProvider.recentDrainEvents = test.recentDrainEvents
			nodeProvider.reservationConflicts = test.reservationConflicts
			nodeProvider.reservationErrors = test.reservationErrors

			for _, node := range test.nodes {
				nodeProvider.nodes[node.NodeID] = node
			}

			// Mirror production hydrateDefaults: in real deployments the suppression window is set
			// before the handler runs, so each test inherits the same 72h default unless it
			// deliberately overrides to exercise a window-edge case.
			if test.config.DomainRedrainSuppressionWindow == 0 {
				test.config.DomainRedrainSuppressionWindow = 72 * time.Hour
			}

			var nodeTriggers []nodeTriggerCall
			var domainTriggers []domainTriggerCall
			test.config.TriggerNodeCallback = func(ctx workflow.Context, node *slurm.Node, drainReason string) error {
				nodeTriggers = append(nodeTriggers, nodeTriggerCall{nodeID: node.NodeID, drainReason: drainReason})
				return test.triggerNodeCallbackErr
			}
			test.config.TriggerDomainCallback = func(ctx workflow.Context, clusterID, nodePattern string, nodes []string, drainReason string) error {
				domainTriggers = append(domainTriggers, domainTriggerCall{clusterID: clusterID, nodePattern: nodePattern, nodes: nodes, drainReason: drainReason})
				return test.triggerDomainCallbackErr
			}

			env := testSuite.NewTestWorkflowEnvironment()
			// Capture the result via closure so we can assert on the full FactCheckActionHandlerResult —
			// FactCheckActionHandlerResult.Errors is []error, which Temporal's JSON data converter cannot
			// round-trip through env.GetWorkflowResult.
			var result *FactCheckActionHandlerResult
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				handler := NewFactCheckActionHandler(test.run, nodeProvider, test.config)
				var err error
				result, err = handler.Execute(ctx)
				return err
			})

			if !env.IsWorkflowCompleted() {
				t.Fatalf("workflow did not complete")
			}

			err := env.GetWorkflowError()
			if test.expectedErrorSubstring != "" {
				if err != nil {
					t.Fatalf("unexpected workflow error: %v", err)
				}
				if len(result.Errors) == 0 {
					t.Fatalf("expected result.Errors to contain an error with substring %q, got none", test.expectedErrorSubstring)
				}
				found := false
				for _, e := range result.Errors {
					if strings.Contains(e.Error(), test.expectedErrorSubstring) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("expected an error containing %q in result.Errors, got: %v", test.expectedErrorSubstring, result.Errors)
				}
				// Skip expectedResult equality check when we expect errors; tests set expectedResult to capture
				// only the trigger/drain summary, and Errors content is asserted above.
			} else {
				if err != nil {
					t.Fatalf("unexpected workflow error: %v", err.Error())
				}
				assert.Equal(t, test.expectedResult, result)
			}
			assert.Equal(t, test.expectedNodeTriggers, nodeTriggers)
			assert.Equal(t, test.expectedDomainTriggers, domainTriggers)
			if test.checkNodeLookupCount {
				assert.Equal(t, test.expectedNodeLookupCount, len(nodeProvider.getNodeByKeyCalls))
			}
		})
	}
}

func TestHandleDrainDomainUsesSingleBulkDrain(t *testing.T) {
	block := topology.NewBlock(0, "block001", "nvl72011-T[01-03]", []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"})
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{block}},
		nodes: map[string]*slurm.Node{
			"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			"nvl72011-T02": {NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
			"nvl72011-T03": {NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
		},
	}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	var actioned []string
	var errs []error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(FactCheckRun{}, nodeProvider, &HandlerConfig{})
		actioned, errs = handler.handleDrainDomain(ctx, FactCheckResult{DrainReason: "[FACT] test-reason"}, block)
		return nil
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow returned error: %v", err)
	}
	assert.Empty(t, errs)
	assert.Equal(t, []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"}, actioned)
	assert.Equal(t, []bulkDrainCall{
		{
			nodeIDs:     []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"},
			reason:      "[FACT] test-reason",
			waitForSync: false,
		},
	}, nodeProvider.bulkDrainCalls)
	assert.Empty(t, nodeProvider.drainNodeCalls, "domain drain must not fall back to per-node DrainNode")
}

func TestHandleDrainDomainExcludesAlreadyActionedNodes(t *testing.T) {
	block := topology.NewBlock(0, "block001", "nvl72011-T[01-03]", []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"})
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{block}},
		nodes: map[string]*slurm.Node{
			"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			"nvl72011-T02": {NodeID: "nvl72011-T02", ScontrolState: []string{"DRAIN"}},
			"nvl72011-T03": {NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
		},
	}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	var actioned []string
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(FactCheckRun{}, nodeProvider, &HandlerConfig{})
		actioned, _ = handler.handleDrainDomain(ctx, FactCheckResult{DrainReason: "[FACT] test-reason"}, block)
		return nil
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow returned error: %v", err)
	}
	assert.Equal(t, []string{"nvl72011-T01", "nvl72011-T03"}, actioned)
	assert.Equal(t, 1, len(nodeProvider.bulkDrainCalls))
	assert.Equal(t, []string{"nvl72011-T01", "nvl72011-T03"}, nodeProvider.bulkDrainCalls[0].nodeIDs)
}

func TestHandleDrainDomainReportsBulkDrainFailure(t *testing.T) {
	block := topology.NewBlock(0, "block001", "nvl72011-T[01-03]", []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"})
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{block}},
		nodes: map[string]*slurm.Node{
			"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			"nvl72011-T02": {NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
			"nvl72011-T03": {NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
		},
		bulkDrainErr: fmt.Errorf("slurm_update error: boom"),
	}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	var actioned []string
	var errs []error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(FactCheckRun{}, nodeProvider, &HandlerConfig{})
		actioned, errs = handler.handleDrainDomain(ctx, FactCheckResult{DrainReason: "[FACT] test-reason"}, block)
		return nil
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow returned error: %v", err)
	}
	assert.Empty(t, actioned)
	assert.Equal(t, 1, len(errs))
	assert.Contains(t, errs[0].Error(), "failed to drain domain nvl72011-T[01-03] (3 nodes attempted, drained subset unknown)")
	assert.Contains(t, errs[0].Error(), "slurm_update error: boom")
}

// The point of the hoist: the Slurm CLI host and its time zone are resolved once per run, while
// every candidate is still queried individually. Move resolution back into the loop and this fails.
func TestExecuteResolvesDrainEventSetupOncePerRun(t *testing.T) {
	block := topology.NewBlock(0, "block001", "nvl72011-T[01-03]", []string{"nvl72011-T01", "nvl72011-T02", "nvl72011-T03"})
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{block}},
		nodes: map[string]*slurm.Node{
			"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			"nvl72011-T02": {NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
			"nvl72011-T03": {NodeID: "nvl72011-T03", ScontrolState: []string{"IDLE"}},
		},
	}
	run := FactCheckRun{Results: []FactCheckResult{
		{Hostname: "nvl72011-T01", Action: "drain", DrainReason: "[FACT] r"},
		{Hostname: "nvl72011-T02", Action: "drain", DrainReason: "[FACT] r"},
		{Hostname: "nvl72011-T03", Action: "drain", DrainReason: "[FACT] r"},
	}}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(run, nodeProvider, &HandlerConfig{
			MaxNodeActionsPerRun: 3, MaxDomainActionsPerRun: 1, UseEntrypoints: true,
			TriggerNodeCallback:   func(workflow.Context, *slurm.Node, string) error { return nil },
			TriggerDomainCallback: func(workflow.Context, string, string, []string, string) error { return nil },
		})
		_, err := handler.Execute(ctx)
		return err
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if nodeProvider.scontrolNodeCalls != 1 {
		t.Fatalf("scontrol node lookups = %d, want 1 (must be hoisted out of the candidate loop)", nodeProvider.scontrolNodeCalls)
	}
	if nodeProvider.timeZoneCalls != 1 {
		t.Fatalf("time zone lookups = %d, want 1 (must be hoisted out of the candidate loop)", nodeProvider.timeZoneCalls)
	}
	if len(nodeProvider.queriedNodes) != 3 {
		t.Fatalf("nodes queried = %d, want 3 (each candidate keeps its own query)", len(nodeProvider.queriedNodes))
	}
}

// A node already drained since its last FACT failure must not be actioned again. Driven through
// Execute so the suppression rule is exercised on the hoisted path, and asserted via queriedNodes so
// it cannot silently pass by falling back to the un-hoisted lookup.
func TestExecuteSkipsRecentlyDrainedNodeOnHoistedPath(t *testing.T) {
	block := topology.NewBlock(0, "block001", "nvl72011-T[01-02]", []string{"nvl72011-T01", "nvl72011-T02"})
	lastFailure := time.Now().Add(-2 * time.Hour)
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{block}},
		nodes: map[string]*slurm.Node{
			"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
			"nvl72011-T02": {NodeID: "nvl72011-T02", ScontrolState: []string{"IDLE"}},
		},
		recentDrainEvents: map[string][]*slurm.DrainEvent{
			// Drained after its last FACT failure, so FACT must not drain it a second time.
			"nvl72011-T01": {{NodeID: "nvl72011-T01", StartTime: time.Now().Add(-time.Hour)}},
		},
	}
	run := FactCheckRun{Results: []FactCheckResult{
		{Hostname: "nvl72011-T01", Action: "drain", DrainReason: "[FACT] r", LastFailureAt: lastFailure},
		{Hostname: "nvl72011-T02", Action: "drain", DrainReason: "[FACT] r", LastFailureAt: lastFailure},
	}}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	var result *FactCheckActionHandlerResult
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(run, nodeProvider, &HandlerConfig{
			MaxNodeActionsPerRun: 2, MaxDomainActionsPerRun: 1, UseEntrypoints: true,
			TriggerNodeCallback:   func(workflow.Context, *slurm.Node, string) error { return nil },
			TriggerDomainCallback: func(workflow.Context, string, string, []string, string) error { return nil },
		})
		var err error
		result, err = handler.Execute(ctx)
		return err
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	// Both were evaluated through the hoisted lookup, so the skip below is that path's decision.
	if len(nodeProvider.queriedNodes) != 2 {
		t.Fatalf("nodes queried via the hoisted lookup = %d, want 2", len(nodeProvider.queriedNodes))
	}
	if len(result.NodesDrained) != 1 || result.NodesDrained[0] != "nvl72011-T02" {
		t.Fatalf("drained = %v, want [nvl72011-T02] (the recently drained node must be skipped)", result.NodesDrained)
	}
}

// Setup that cannot be resolved fails the run rather than quietly reverting to the per-node
// lookups, which cost three SSH round trips each and are what exhausts the workflow timeout.
// Both resolution steps are covered: they are separate calls now, so one knob cannot pin both.
func TestExecuteFailsWhenDrainEventSetupCannotResolve(t *testing.T) {
	tests := []struct {
		name            string
		scontrolNodeErr error
		timeZoneErr     error
		wantErr         string
	}{
		{name: "scontrol node", scontrolNodeErr: fmt.Errorf("scontrol host unreachable"), wantErr: "scontrol host unreachable"},
		{name: "time zone", timeZoneErr: fmt.Errorf("timedatectl failed"), wantErr: "timedatectl failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			block := topology.NewBlock(0, "block001", "nvl72011-T[01-02]", []string{"nvl72011-T01", "nvl72011-T02"})
			nodeProvider := &TestNodeProvider{
				topologyEnabled: true,
				topology:        &topology.Topology{Blocks: []*topology.Block{block}},
				nodes: map[string]*slurm.Node{
					"nvl72011-T01": {NodeID: "nvl72011-T01", ScontrolState: []string{"IDLE"}},
				},
				scontrolNodeErr: tt.scontrolNodeErr,
				timeZoneErr:     tt.timeZoneErr,
			}
			run := FactCheckRun{Results: []FactCheckResult{
				{Hostname: "nvl72011-T01", Action: "drain", DrainReason: "[FACT] r"},
			}}

			var testSuite testsuite.WorkflowTestSuite
			env := testSuite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				handler := NewFactCheckActionHandler(run, nodeProvider, &HandlerConfig{MaxNodeActionsPerRun: 1})
				_, err := handler.Execute(ctx)
				return err
			})

			if !env.IsWorkflowCompleted() {
				t.Fatalf("workflow did not complete")
			}
			err := env.GetWorkflowError()
			if err == nil {
				t.Fatalf("Execute() error = nil, want the setup failure to be propagated")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Execute() error = %v, want it to wrap %q", err, tt.wantErr)
			}
			if nodeProvider.scontrolNodeCalls != 1 {
				t.Fatalf("scontrol node attempts = %d, want 1", nodeProvider.scontrolNodeCalls)
			}
			if len(nodeProvider.queriedNodes) != 0 {
				t.Fatalf("nodes queried = %d, want 0 (no work should happen after a setup failure)", len(nodeProvider.queriedNodes))
			}
		})
	}
}

// A run with nothing to evaluate must not pay the setup's two SSH round trips.
func TestExecuteSkipsDrainEventSetupWhenNoActions(t *testing.T) {
	nodeProvider := &TestNodeProvider{
		topologyEnabled: true,
		topology:        &topology.Topology{Blocks: []*topology.Block{}},
		nodes:           map[string]*slurm.Node{},
	}

	var testSuite testsuite.WorkflowTestSuite
	env := testSuite.NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		handler := NewFactCheckActionHandler(FactCheckRun{}, nodeProvider, &HandlerConfig{MaxNodeActionsPerRun: 1})
		_, err := handler.Execute(ctx)
		return err
	})

	if !env.IsWorkflowCompleted() {
		t.Fatalf("workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if nodeProvider.scontrolNodeCalls != 0 {
		t.Fatalf("scontrol node attempts = %d, want 0 for a run with no actions", nodeProvider.scontrolNodeCalls)
	}
	if nodeProvider.timeZoneCalls != 0 {
		t.Fatalf("time zone attempts = %d, want 0 for a run with no actions", nodeProvider.timeZoneCalls)
	}
}
