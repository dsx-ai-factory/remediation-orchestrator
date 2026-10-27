// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"fmt"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
)

type NodeResult struct {
	Passed bool

	PermanentFailureReason string

	Error        string
	FailureCount int
}

type Phase struct {
	Name   string
	Number int

	Groups []*NodeGroup

	groupsByID map[string]*NodeGroup

	GroupFailures map[string]string
	NodeResults   map[string]NodeResult

	// UnusedUnknown contains nodes that were in the unknown pool but couldn't
	// be formed into valid groups for this phase
	UnusedUnknown []string

	now func() time.Time
}

type PhaseOption func(*Phase)

func NewPhase(now func() time.Time, number int, groups []*NodeGroup, opts ...PhaseOption) *Phase {
	p := &Phase{
		Number:        number,
		Groups:        groups,
		GroupFailures: make(map[string]string),
		NodeResults:   make(map[string]NodeResult),
		UnusedUnknown: []string{},
		groupsByID:    make(map[string]*NodeGroup),

		now: now,
	}

	for _, opt := range opts {
		opt(p)
	}

	p.reindexGroups()
	return p
}

func WithName(name string) PhaseOption {
	return func(p *Phase) {
		p.Name = name
	}
}

func (p *Phase) reindexGroups() {
	p.groupsByID = make(map[string]*NodeGroup, len(p.Groups))
	for _, g := range p.Groups {
		if g.ID != "" {
			p.groupsByID[g.ID] = g
		}
	}
}

// getGroup retrieves a group by ID or returns nil when not present. It is a
// thin wrapper around the map to centralise nil-checks.
func (p *Phase) getGroup(id string) *NodeGroup {
	return p.groupsByID[id]
}

func (p *Phase) nodesForNextPhase() (pass []string, permanentFail []string) {
	excludeNodes := make(map[string]bool)

	// Exclude permanently failed nodes
	for nodeID, result := range wfutil.Iterate(p.NodeResults) {
		if result.PermanentFailureReason != "" {
			permanentFail = append(permanentFail, nodeID)
			excludeNodes[nodeID] = true
		}
	}

	// All nodes from passed groups are eligible, except excluded ones
	for _, group := range p.Groups {
		switch group.Status {
		case GroupStatusPassed:
			for _, node := range group.Nodes {
				if !excludeNodes[node] {
					pass = append(pass, node)
				}
			}
		case GroupStatusFailed:
			for _, node := range group.Nodes {
				if !excludeNodes[node] {
					pass = append(pass, node)
				}
			}
		}
	}

	return pass, permanentFail
}

func (p *Phase) Results() ([]*NodeGroup, []*NodeGroup) {
	var failed, passed []*NodeGroup

	for _, group := range p.Groups {
		_, exists := p.GroupFailures[group.ID]
		if !exists {
			passed = append(passed, group)
		} else {
			failed = append(failed, group)
		}
	}

	return failed, passed
}

// PassGroup records a successful group validation
func (p *Phase) PassGroup(
	groupID string,
	nodeResults map[string]NodeResult,
) error {
	group := p.getGroup(groupID)
	if group == nil {
		return fmt.Errorf("group %s not found in phase %d", groupID, p.Number)
	}

	// Validate that reported node issues belong to this group
	nodeSet := make(map[string]bool)
	for _, node := range group.Nodes {
		nodeSet[node] = true
	}

	for nodeID := range wfutil.DeterministicKeys(nodeResults) {
		if !nodeSet[nodeID] {
			return fmt.Errorf("node %s not in group %s", nodeID, groupID)
		}
	}

	// Update group status
	group.Status = GroupStatusPassed
	group.CompletedAt = p.now()

	// Record any node issues (missing nodes during otherwise successful test)
	for nodeID, result := range wfutil.Iterate(nodeResults) {
		p.NodeResults[nodeID] = result
	}

	// Ensure this group is NOT in failures map
	delete(p.GroupFailures, groupID)

	return nil
}

// FailGroup records a failed group validation
func (p *Phase) FailGroup(
	groupID string,
	workflowError string,
	nodeResults map[string]NodeResult, // Nodes that went missing/died
) error {
	group := p.getGroup(groupID)
	if group == nil {
		return fmt.Errorf("group %s not found in phase %d", groupID, p.Number)
	}

	// Validate that reported node issues belong to this group
	nodeSet := make(map[string]bool)
	for _, node := range group.Nodes {
		nodeSet[node] = true
	}

	for nodeID := range wfutil.Iterate(nodeResults) {
		if !nodeSet[nodeID] {
			return fmt.Errorf("node %s not in group %s", nodeID, groupID)
		}
	}

	group.Status = GroupStatusFailed
	group.Error = workflowError
	group.CompletedAt = p.now()

	// Record the group failure
	p.GroupFailures[groupID] = workflowError

	// Record any specific node issues
	for nodeID, result := range wfutil.Iterate(nodeResults) {
		p.NodeResults[nodeID] = result
	}

	return nil
}

// SetGroupRunning marks a group as currently being validated
func (p *Phase) SetGroupRunning(groupID string) error {
	g := p.getGroup(groupID)
	if g == nil {
		return fmt.Errorf("group %s not found in phase %d", groupID, p.Number)
	}
	if g.Status != GroupStatusPending {
		return fmt.Errorf("group %s is not in pending state (current: %s)", groupID, g.Status)
	}
	g.Status = GroupStatusRunning
	return nil
}

// GetPendingGroups returns all groups that haven't been tested yet
func (p *Phase) GetPendingGroups() []*NodeGroup {
	pending := make([]*NodeGroup, 0)
	for _, g := range p.Groups {
		if g.Status == GroupStatusPending {
			pending = append(pending, g)
		}
	}
	return pending
}

// GetRunningGroups returns all groups currently being tested
func (p *Phase) GetRunningGroups() []*NodeGroup {
	running := make([]*NodeGroup, 0)
	for _, g := range p.Groups {
		if g.Status == GroupStatusRunning {
			running = append(running, g)
		}
	}
	return running
}

// IsComplete returns true if all groups have been tested
func (p *Phase) IsComplete() bool {
	for _, g := range p.Groups {
		if g.Status == GroupStatusPending || g.Status == GroupStatusRunning {
			return false
		}
	}
	return true
}

// GetGroupByID returns a group by its ID
func (p *Phase) GetGroupByID(groupID string) (*NodeGroup, error) {
	if g := p.getGroup(groupID); g != nil {
		return g, nil
	}
	return nil, fmt.Errorf("group %s not found in phase %d", groupID, p.Number)
}

// getAllNodes returns all unique nodes in this phase
func (p *Phase) getAllNodes() []string {
	nodeSet := make(map[string]bool)
	for _, g := range p.Groups {
		for _, node := range g.Nodes {
			nodeSet[node] = true
		}
	}

	nodes := make([]string, 0, len(nodeSet))
	for node := range nodeSet {
		nodes = append(nodes, node)
	}
	return nodes
}
