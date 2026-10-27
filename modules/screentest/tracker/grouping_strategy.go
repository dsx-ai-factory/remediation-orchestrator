// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"fmt"
	"log/slog"
	"regexp"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/topology"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
)

// GroupingStrategy defines how to group nodes for initial testing
type GroupingStrategy interface {
	// GroupNodes takes a list of nodes and returns initial groups
	GroupNodes(nodes []string, minGroupSize int) (groupsToTest []*NodeGroup, permanentFailReasons map[string]string)
}

// GroupingFunc is a function that implements GroupingStrategy
type GroupingFunc func(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string)

// GroupNodes implements GroupingStrategy for GroupingFunc
func (f GroupingFunc) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	return f(nodes, minGroupSize)
}

// RandomGroupingStrategy groups nodes randomly by specified size
type RandomGroupingStrategy struct {
	RNG         temporalutil.RNG
	GroupSize   int  // Target size for each group (0 means use minGroupSize)
	AllowUneven bool // Allow last group to be smaller than GroupSize
}

// GroupNodes implements GroupingStrategy for RandomGroupingStrategy
func (s *RandomGroupingStrategy) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	if len(nodes) == 0 {
		return nil, nil
	}

	targetSize := s.GroupSize
	if targetSize <= 0 {
		targetSize = minGroupSize
	}
	if targetSize <= 0 {
		targetSize = 1
	}

	shuffled := make([]string, len(nodes))
	copy(shuffled, nodes)
	s.RNG.Shuffle(len(shuffled), func(i, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})

	groups := make([]*NodeGroup, 0)
	permanentFailReasons := make(map[string]string)

	for i := 0; i < len(shuffled); i += targetSize {
		end := i + targetSize
		if end > len(shuffled) {
			end = len(shuffled)
		}

		// Handle last group
		groupNodes := shuffled[i:end]
		if len(groupNodes) < minGroupSize && !s.AllowUneven && len(groups) > 0 {
			// Merge with previous group
			lastGroup := groups[len(groups)-1]
			lastGroup.Nodes = append(lastGroup.Nodes, groupNodes...)
		} else if len(groupNodes) >= minGroupSize || s.AllowUneven || len(groups) == 0 {
			// new group
			group := &NodeGroup{
				Nodes:  groupNodes,
				Type:   GroupTypeInitial,
				Status: GroupStatusPending,
			}
			groups = append(groups, group)
		} else {
			// These nodes can't form a valid group
			for _, node := range groupNodes {
				permanentFailReasons[node] = fmt.Sprintf("insufficient nodes to form group (have %d, need %d)", len(groupNodes), minGroupSize)
			}
		}
	}

	return groups, permanentFailReasons
}

// RegexGroupingStrategy groups nodes based on a regex pattern with capture groups
type RegexGroupingStrategy struct {
	Pattern    string // Regex pattern with capture groups
	GroupIndex int    // Which capture group to use for grouping (1-based)
}

// GroupNodes implements GroupingStrategy for RegexGroupingStrategy
func (s *RegexGroupingStrategy) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	if len(nodes) == 0 || s.Pattern == "" {
		return nil, nil
	}

	re, err := regexp.Compile(s.Pattern)
	if err != nil {
		// Fall back to single group
		return []*NodeGroup{{
			Nodes:  nodes,
			Type:   GroupTypeInitial,
			Status: GroupStatusPending,
		}}, nil
	}

	// Group nodes by extracted value
	groupMap := make(map[string][]string)
	ungrouped := make([]string, 0)

	for _, node := range nodes {
		matches := re.FindStringSubmatch(node)
		if len(matches) > s.GroupIndex {
			groupKey := matches[s.GroupIndex]
			groupMap[groupKey] = append(groupMap[groupKey], node)
		} else {
			ungrouped = append(ungrouped, node)
		}
	}

	// Convert to NodeGroup structs
	groups := make([]*NodeGroup, 0)

	// Always sort keys for determinism
	for key := range wfutil.DeterministicKeys(groupMap) {
		nodes := groupMap[key]
		group := &NodeGroup{
			Nodes:  nodes,
			Type:   GroupTypeInitial,
			Status: GroupStatusPending,
		}
		groups = append(groups, group)
	}

	// Handle ungrouped nodes
	if len(ungrouped) > 0 {
		if minGroupSize <= 1 {
			// Create individual groups
			for _, node := range ungrouped {
				group := &NodeGroup{
					Nodes:  []string{node},
					Type:   GroupTypeInitial,
					Status: GroupStatusPending,
				}
				groups = append(groups, group)
			}
		} else {
			// Create groups respecting minimum size
			for i := 0; i < len(ungrouped); i += minGroupSize {
				end := i + minGroupSize
				if end > len(ungrouped) {
					end = len(ungrouped)
				}

				if end-i >= minGroupSize || (i == 0 && end == len(ungrouped)) {
					group := &NodeGroup{
						Nodes:  ungrouped[i:end],
						Type:   GroupTypeInitial,
						Status: GroupStatusPending,
					}
					groups = append(groups, group)
				} else if len(groups) > 0 {
					// Merge with last group
					groups[len(groups)-1].Nodes = append(groups[len(groups)-1].Nodes, ungrouped[i:end]...)
				}
			}
		}
	}

	return groups, nil
}

// PrecomputedGroupingStrategy uses pre-computed groups
type PrecomputedGroupingStrategy struct {
	Groups []*NodeGroup
}

// GroupNodes implements GroupingStrategy for PrecomputedGroupingStrategy
func (s *PrecomputedGroupingStrategy) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	// Validate that all nodes in groups are in the provided node list
	nodeSet := make(map[string]bool)
	for _, node := range nodes {
		nodeSet[node] = true
	}

	validGroups := make([]*NodeGroup, 0)
	for _, group := range s.Groups {
		// Validate all nodes in group exist
		valid := true
		for _, node := range group.Nodes {
			if !nodeSet[node] {
				valid = false
				break
			}
		}

		if valid && len(group.Nodes) > 0 {
			// Ensure required fields are set
			if group.Type == 0 {
				group.Type = GroupTypeInitial
			}
			if group.Status == 0 {
				group.Status = GroupStatusPending
			}
			validGroups = append(validGroups, group)
		}
	}

	return validGroups, nil
}

// SingleGroupStrategy creates a strategy that puts all nodes in a single group
func SingleGroupStrategy() GroupingStrategy {
	return GroupingFunc(func(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
		if len(nodes) == 0 {
			return nil, nil
		}

		if len(nodes) < minGroupSize {
			// All nodes fail if we don't have enough
			permanentFailReasons := make(map[string]string)
			for _, node := range nodes {
				permanentFailReasons[node] = fmt.Sprintf("insufficient total nodes (have %d, need %d)", len(nodes), minGroupSize)
			}
			return nil, permanentFailReasons
		}

		return []*NodeGroup{{
			Nodes:  nodes,
			Type:   GroupTypeInitial,
			Status: GroupStatusPending,
		}}, nil
	})
}

// IndividualGroupingStrategy creates one group per node
type IndividualGroupingStrategy struct{}

// GroupNodes implements GroupingStrategy for IndividualGroupingStrategy
func (s *IndividualGroupingStrategy) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	if len(nodes) == 0 {
		return nil, nil
	}

	groups := make([]*NodeGroup, 0, len(nodes))
	for _, node := range nodes {
		group := &NodeGroup{
			Nodes:  []string{node},
			Type:   GroupTypeInitial,
			Status: GroupStatusPending,
		}
		groups = append(groups, group)
	}

	return groups, nil
}

type SlurmTopologyGroupingStrategy struct {
	Topology *topology.Topology
}

func (s *SlurmTopologyGroupingStrategy) GroupNodes(nodes []string, minGroupSize int) ([]*NodeGroup, map[string]string) {
	groupMap := make(map[int][]string)
	permanentFailReasons := make(map[string]string)

	for _, node := range nodes {
		block, err := s.Topology.FindBlockForHostname(node)
		if err != nil {
			slog.Error("error finding block for node", "node", node, "error", err)
			permanentFailReasons[node] = fmt.Sprintf("error finding block for node: %s", err)
			continue
		}
		groupMap[block.Index] = append(groupMap[block.Index], node)
	}

	groups := make([]*NodeGroup, 0)
	for idx := range wfutil.DeterministicKeys(groupMap) {
		nodes := groupMap[idx]
		slog.Info("grouping nodes", "idx", idx, "minGroupSize", minGroupSize, "nodes", nodes)
		if len(nodes) < minGroupSize {
			for _, node := range nodes {
				permanentFailReasons[node] = fmt.Sprintf("insufficient nodes to form group (have %d, need %d)", len(nodes), minGroupSize)
			}
			continue
		}
		groups = append(groups, &NodeGroup{
			Nodes:  nodes,
			Type:   GroupTypeInitial,
			Status: GroupStatusPending,
		})
	}
	return groups, permanentFailReasons
}
