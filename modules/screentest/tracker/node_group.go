// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import "time"

// GroupStatus represents the status of a group validation
type GroupStatus int

const (
	GroupStatusPending GroupStatus = iota
	GroupStatusRunning
	GroupStatusPassed
	GroupStatusFailed
)

func (s GroupStatus) String() string {
	switch s {
	case GroupStatusPending:
		return "pending"
	case GroupStatusRunning:
		return "running"
	case GroupStatusPassed:
		return "passed"
	case GroupStatusFailed:
		return "failed"
	default:
		return "unknown"
	}
}

// GroupType indicates the type of validation test
type GroupType int

const (
	GroupTypeInitial   GroupType = iota // user injected groups to start the first phases
	GroupTypeSplit                      // bisect from a larger failed group
	GroupTypeMerge                      // Merge test between groups
	GroupTypeRecombine                  // Recombination of unknown nodes
)

func (t GroupType) String() string {
	switch t {
	case GroupTypeInitial:
		return "initial"
	case GroupTypeSplit:
		return "split"
	case GroupTypeMerge:
		return "merge"
	case GroupTypeRecombine:
		return "recombine"
	default:
		return "unknown"
	}
}

// NodeGroup represents a group of nodes to be validated together
type NodeGroup struct {
	ID     string
	Nodes  []string // List of node hostnames
	Type   GroupType
	Status GroupStatus
	Error  string

	CreatedAt   time.Time
	CompletedAt time.Time

	MergeAttempts int
}

func (ng *NodeGroup) Size() int {
	return len(ng.Nodes)
}

// NodeSet converts the Nodes slice into a Set for convenient membership checks.
func (ng *NodeGroup) NodeSet() Set[string] {
	return NewSet(ng.Nodes...)
}

// ContainsAllNodes reports whether ng contains every node that appears in other.
func (ng *NodeGroup) ContainsAllNodes(other *NodeGroup) bool {
	set := ng.NodeSet()
	for _, n := range other.Nodes {
		if !set.Contains(n) {
			return false
		}
	}
	return true
}
