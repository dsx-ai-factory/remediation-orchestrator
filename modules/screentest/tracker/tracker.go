// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package tracker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/wfutil"
)

var (
	ErrConverged  = errors.New("converged to final group")
	ErrDiverging  = errors.New("test is diverging - max group size decreasing")
	ErrNoProgress = errors.New("cannot create new groups - all combinations tested")
)

type TrackerOption func(*Tracker)

// WithFixedPhases sets the fixed group strategies and phase names for the tracker.
// The length of fixedGroupStrategies and fixedPhaseNames must be the same.
func WithFixedPhases(fixedGroupStrategies []GroupingStrategy, fixedPhaseNames []string) TrackerOption {
	return func(t *Tracker) {
		t.fixedGroupStrategies = fixedGroupStrategies
		t.fixedPhaseNames = fixedPhaseNames
	}
}

func WithSieveEnabled(enabled bool) TrackerOption {
	return func(t *Tracker) {
		t.sieveEnabled = enabled
	}
}

func WithRNG(rng temporalutil.RNG) TrackerOption {
	return func(t *Tracker) {
		t.rng = rng
	}
}

func WithNow(now func() time.Time) TrackerOption {
	return func(t *Tracker) {
		t.now = now
	}
}

func WithMaxNodeFailures(max int) TrackerOption {
	return func(t *Tracker) {
		t.maxNodeFailures = max
	}
}

func WithMinGroupSize(min int) TrackerOption {
	return func(t *Tracker) {
		t.minGroupSize = min
	}
}

var defaultOptions = []TrackerOption{
	WithFixedPhases([]GroupingStrategy{}, []string{"default"}),
	WithSieveEnabled(true), // Sieve mode enabled by default
	WithNow(time.Now),
}

type Tracker struct {
	nodes []string

	minGroupSize          int
	maxGroupMergeAttempts int
	sieveEnabled          bool // Control whether sieve mode is used after fixed phases

	rng temporalutil.RNG
	now func() time.Time

	recombineRegexp *regexp.Regexp

	currentPhaseNumber   int
	phases               []*Phase
	fixedGroupStrategies []GroupingStrategy
	fixedPhaseNames      []string

	// Track all groups ever created by their ID
	allGroups map[string]*NodeGroup

	// Track stable phases for convergence detection
	stablePhaseCount int
	lastStableGroups []string // Group IDs from last stable phase

	// Track node failure counts across groups
	maxNodeFailures int // Max failures before marking permanent
	nodeResults     map[string]NodeResult
}

func NewTracker(nodeList []string, opts ...TrackerOption) *Tracker {
	t := &Tracker{
		nodes:            nodeList,
		allGroups:        make(map[string]*NodeGroup),
		stablePhaseCount: 0,
		lastStableGroups: []string{},
		nodeResults:      make(map[string]NodeResult),
		maxNodeFailures:  5, // Default threshold
	}
	for _, opt := range defaultOptions {
		opt(t)
	}
	for _, opt := range opts {
		opt(t)
	}

	return t
}

func (t *Tracker) NewPhase() (*Phase, error) {
	// Exclude permanently failed nodes from consideration
	phaseNodes := make([]string, 0, len(t.nodes))
	permanentFailSet := NewSet(t.GetPermanentFailures()...)

	for _, node := range t.nodes {
		if !permanentFailSet.Contains(node) {
			phaseNodes = append(phaseNodes, node)
		}
	}

	// Also exclude nodes that have been specifically marked as failed in previous phases
	if len(t.phases) > 0 {
		lastPhase := t.phases[len(t.phases)-1]
		for nodeID, result := range wfutil.Iterate(lastPhase.NodeResults) {
			if result.PermanentFailureReason != "" {
				permanentFailSet.Add(nodeID)
			}
		}

		// Re-filter phase nodes
		filteredNodes := make([]string, 0, len(phaseNodes))
		for _, node := range phaseNodes {
			if !permanentFailSet.Contains(node) {
				filteredNodes = append(filteredNodes, node)
			}
		}
		phaseNodes = filteredNodes
	}

	sort.Strings(phaseNodes)

	var p *Phase
	isFixedPhase := false
	if t.currentPhaseNumber < len(t.fixedGroupStrategies) {
		isFixedPhase = true
		p = t.constructFixedGroupsPhase(phaseNodes)
	} else if t.sieveEnabled && len(t.phases) > 0 {
		// Only construct sieve phases if sieve mode is enabled
		p = t.constructSievePhase(phaseNodes, t.phases[len(t.phases)-1])
	} else {
		// No more phases available
		if !t.sieveEnabled {
			// When sieve is disabled, check if we have any passing configuration from fixed phases
			bestConfig, _ := t.GetBestConfiguration()
			if len(bestConfig) > 0 {
				return nil, ErrConverged
			} else {
				return nil, fmt.Errorf("fixed phases completed without finding viable configuration: %w", ErrNoProgress)
			}
		}
		// This shouldn't happen normally, but handle gracefully
		return nil, errors.New("no previous phase for sieve construction")
	}

	// assign IDs to all groups from the phase
	for _, phg := range p.Groups {
		phg.ID = generateGroupID(phg.Nodes)
	}

	// Refresh phase's internal index now that IDs are set.
	p.reindexGroups()

	if !isFixedPhase {
		// Check for convergence
		if len(p.Groups) == 0 || t.isDiverging() {
			// No new groups could be created

			// Check if we have found any passing configuration
			bestConfig, _ := t.GetBestConfiguration()

			if len(bestConfig) > 0 {
				// We have a working configuration and can't improve it
				return nil, ErrConverged
			} else {
				// No passing groups found at all
				return nil, fmt.Errorf("no viable groups found: %w", ErrNoProgress)
			}
		}

		// Also check for stable configuration with repeated groups
		if len(t.phases) > 0 {
			lastPhase := t.phases[len(t.phases)-1]
			if lastPhase.IsComplete() {
				passedGroups := make([]*NodeGroup, 0)
				for _, g := range lastPhase.Groups {
					if g.Status == GroupStatusPassed {
						passedGroups = append(passedGroups, g)
					}
				}

				// Extract group IDs from passed groups
				groupIDs := make([]string, len(passedGroups))
				for i, g := range passedGroups {
					groupIDs[i] = g.ID
				}
				sort.Strings(groupIDs)

				// Check for single group convergence
				if len(passedGroups) == 1 && len(p.Groups) == 1 && p.Groups[0].ID == passedGroups[0].ID {
					// Same single group being tested again
					return nil, ErrConverged
				}

				// Check for stable multi-group
				if len(groupIDs) > 0 && t.isStableConfiguration(groupIDs) {
					t.stablePhaseCount++
					if t.stablePhaseCount >= 2 {
						return nil, ErrConverged
					}
				} else if len(groupIDs) > 0 {
					t.stablePhaseCount = 1
					t.lastStableGroups = groupIDs
				}
			}
		}
	}

	t.currentPhaseNumber++
	t.phases = append(t.phases, p)

	return p, nil
}

func (t *Tracker) constructSievePhase(phaseNodes []string, lastPhase *Phase) *Phase {
	failedGroups, passedGroups := lastPhase.Results()

	// Filter groups by eligible nodes
	failedGroups = allowListNodesInGroups(phaseNodes, failedGroups)
	passedGroups = allowListNodesInGroups(phaseNodes, passedGroups)

	// Split failed groups
	parentGroupsOfFailures, unknownNodes, permanentFailures := t.splitFailedGroups(failedGroups)

	t.failNodes(permanentFailures)

	// Collect unknown nodes from last phase
	unknownNodes = append(unknownNodes, lastPhase.UnusedUnknown...)

	// IMPORTANT: Collect all unmerged passed groups from previous phases
	// but ensure we don't violate the constraint of one node per group per phase
	allUnmergedPassed := t.collectUnmergedPassedGroups(passedGroups)

	// Create merge groups from all unmerged passed groups
	phaseGroups := t.createMergeGroups(allUnmergedPassed)

	// Try to merge parents of failed groups
	phaseGroups = append(phaseGroups, t.createMergeGroups(parentGroupsOfFailures)...)

	// Recombine unknown nodes
	recombinedGroups, unusedUnknown := t.recombineUnknown(unknownNodes)
	phaseGroups = append(phaseGroups, recombinedGroups...)

	// If no new groups can be created, this is either convergence or an error
	if len(phaseGroups) == 0 {
		// Return empty phase - let NewPhase handle the convergence/error logic
		phase := NewPhase(t.now, t.currentPhaseNumber+1, []*NodeGroup{})
		phase.UnusedUnknown = unusedUnknown
		return phase
	}

	// Sort groups by size
	sort.Slice(phaseGroups, func(i, j int) bool {
		return len(phaseGroups[i].Nodes) > len(phaseGroups[j].Nodes)
	})

	phase := NewPhase(t.now, t.currentPhaseNumber+1, phaseGroups)
	phase.UnusedUnknown = unusedUnknown
	return phase
}

func (t *Tracker) splitFailedGroups(failedGroups []*NodeGroup) ([]*NodeGroup, []string, map[string]string) {
	var (
		groups       []*NodeGroup
		unknownNodes []string
	)

	sort.Slice(failedGroups, func(i, j int) bool {
		return len(failedGroups[i].Nodes) > len(failedGroups[j].Nodes)
	})

	// 1. Determine permanent failures first so they can be excluded.
	permanentSet := t.identifyPermanentFailures(failedGroups)
	// Materialise map with default reason for downstream consumers.
	permanentFailures := make(map[string]string, permanentSet.Len())
	for node := range wfutil.Iterate(permanentSet) {
		permanentFailures[node] = "node was in too many failed groups"
	}

	// 2. Process each failed group individually.
	for _, fg := range failedGroups {
		newGroups, unknown := t.processFailedGroup(fg, permanentSet)
		groups = append(groups, newGroups...)
		unknownNodes = append(unknownNodes, unknown...)
	}

	// Deduplicate unknown nodes
	unknownSet := NewSet(unknownNodes...)
	unknownNodes = unknownSet.ToSlice()

	return groups, unknownNodes, permanentFailures
}

// identifyPermanentFailures scans nodes across failed groups and flags any that
// have exceeded the maximum failure threshold.
func (t *Tracker) identifyPermanentFailures(failedGroups []*NodeGroup) Set[string] {
	permanentSet := NewSet[string]()
	checkedNodes := NewSet[string]()

	for _, fg := range failedGroups {
		for _, node := range fg.Nodes {
			if checkedNodes.Contains(node) {
				continue
			}
			checkedNodes.Add(node)

			if t.nodeResults[node].PermanentFailureReason != "" {
				permanentSet.Add(node)
			}
		}
	}

	return permanentSet
}

// processFailedGroup attempts to split the failed group to localise the
// failing nodes. It returns any newly-created split groups and the set of nodes
// that could not be placed into new groups (these become "unknown"). Nodes
// listed in permanentSet are ignored.
func (t *Tracker) processFailedGroup(
	fg *NodeGroup,
	permanentSet Set[string],
) (createdGroups []*NodeGroup, unknownNodes []string) {
	// Filter out permanent failures from this group
	eligibleNodes := make([]string, 0, len(fg.Nodes))
	for _, node := range fg.Nodes {
		if !permanentSet.Contains(node) {
			eligibleNodes = append(eligibleNodes, node)
		}
	}

	// Nothing to do if no eligible nodes remain.
	if len(eligibleNodes) == 0 {
		return nil, nil
	}

	// Decide whether we can bisect; otherwise push nodes to unknown pool.
	if len(eligibleNodes) < t.minGroupSize*2 {
		return nil, eligibleNodes
	}

	// Attempt bisecting up to N times, shuffling after first attempt.
	const maxBisectAttempts = 5
	for attempt := 0; attempt < maxBisectAttempts; attempt++ {
		nodes := append([]string(nil), eligibleNodes...)

		if attempt == 0 {
			sort.Strings(nodes)
		} else {
			t.rng.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
		}

		mid := len(nodes) / 2
		left, right := nodes[:mid], nodes[mid:]

		// If both splits were tested and passed, try another permutation.
		if t.bothSplitsPassed(left, right) {
			continue
		}

		// Create up to two new groups if they haven't been tried.
		created := t.createSplitGroups(fg, left, right)
		if len(created) > 0 {
			return created, nil
		}
	}

	// Couldn't derive a new informative split – send nodes back to unknown.
	return nil, eligibleNodes
}

// bothSplitsPassed reports true when both node-slices correspond to groups that
// have already been tested and passed.
func (t *Tracker) bothSplitsPassed(a, b []string) bool {
	if !t.hasGroupBeenTested(a) || !t.hasGroupBeenTested(b) {
		return false
	}

	g1 := t.allGroups[generateGroupID(a)]
	g2 := t.allGroups[generateGroupID(b)]
	return g1.Status == GroupStatusPassed && g2.Status == GroupStatusPassed
}

// createSplitGroups registers and returns new split groups for the provided
// node slices (left & right) when they haven't been tested before.
func (t *Tracker) createSplitGroups(parent *NodeGroup, left, right []string) []*NodeGroup {
	var out []*NodeGroup

	if !t.hasGroupBeenTested(left) {
		g := &NodeGroup{
			ID:        generateGroupID(left),
			Nodes:     left,
			Type:      GroupTypeSplit,
			Status:    GroupStatusPending,
			CreatedAt: t.now(),
		}
		t.registerGroup(g)
		out = append(out, g)
	}

	if !t.hasGroupBeenTested(right) {
		g := &NodeGroup{
			ID:        generateGroupID(right),
			Nodes:     right,
			Type:      GroupTypeSplit,
			Status:    GroupStatusPending,
			CreatedAt: t.now(),
		}
		t.registerGroup(g)
		out = append(out, g)
	}

	return out
}

func (t *Tracker) createMergeGroups(groups []*NodeGroup) []*NodeGroup {
	if len(groups) < 2 {
		// Can't create merges with less than 2 groups
		return nil
	}

	// Try different ordering strategies to find new combinations
	maxOrderingAttempts := 3

	var result []*NodeGroup

	for attempt := 0; attempt < maxOrderingAttempts; attempt++ {
		allGroups := make([]*NodeGroup, 0)

		// Sort groups differently on each attempt
		sortedGroups := make([]*NodeGroup, len(groups))
		copy(sortedGroups, groups)

		if attempt == 0 {
			// First attempt: sort by size
			sort.Slice(sortedGroups, func(i, j int) bool {
				return len(sortedGroups[i].Nodes) > len(sortedGroups[j].Nodes)
			})
		} else {
			// Subsequent attempts: shuffle
			t.rng.Shuffle(len(sortedGroups), func(i, j int) {
				sortedGroups[i], sortedGroups[j] = sortedGroups[j], sortedGroups[i]
			})
		}

		used := make(map[int]bool)

		for i := 0; i < len(sortedGroups); i++ {
			if used[i] {
				continue
			}

			for j := i + 1; j < len(sortedGroups); j++ {
				if used[j] {
					continue
				}

				// Check if either parent group has exceeded merge attempts
				if t.maxGroupMergeAttempts > 0 && (sortedGroups[i].MergeAttempts >= t.maxGroupMergeAttempts ||
					sortedGroups[j].MergeAttempts >= t.maxGroupMergeAttempts) {
					continue
				}

				// Check if groups have overlapping nodes using Set helper
				if sortedGroups[i].NodeSet().Intersects(sortedGroups[j].NodeSet()) {
					continue
				}

				// Check if this combination has been tested
				mergedNodes := append([]string{}, sortedGroups[i].Nodes...)
				mergedNodes = append(mergedNodes, sortedGroups[j].Nodes...)

				if !t.hasGroupBeenTested(mergedNodes) {
					// Create new merge group
					mergeGroup := &NodeGroup{
						ID:            generateGroupID(mergedNodes),
						Nodes:         mergedNodes,
						Type:          GroupTypeMerge,
						Status:        GroupStatusPending,
						CreatedAt:     t.now(),
						MergeAttempts: 0, // This is a new group, starts at 0
					}

					allGroups = append(allGroups, mergeGroup)
					t.registerGroup(mergeGroup)

					// Increment merge attempts on the parent groups
					sortedGroups[i].MergeAttempts++
					sortedGroups[j].MergeAttempts++

					used[i] = true
					used[j] = true
					break
				}
			}
		}

		// Don't include unmerged groups in the current phase
		// They will be picked up by collectUnmergedPassedGroups in future phases

		// If we found new merges, we're done
		if len(allGroups) > 0 {
			result = allGroups
			break
		}
	}

	return result
}

func (t *Tracker) recombineUnknown(unknownNodes []string) ([]*NodeGroup, []string) {
	if len(unknownNodes) < t.minGroupSize {
		// Not enough nodes to form a group - all are unused
		return nil, unknownNodes
	}

	groups := make([]*NodeGroup, 0)
	maxRecombineAttempts := 256
	usedNodes := NewSet[string]()

	for attempt := 0; attempt < maxRecombineAttempts && len(unknownNodes) >= t.minGroupSize; attempt++ {
		// Shuffle nodes for random recombination
		shuffled := make([]string, 0)
		for _, node := range unknownNodes {
			if !usedNodes.Contains(node) {
				shuffled = append(shuffled, node)
			}
		}

		if len(shuffled) < t.minGroupSize {
			break
		}

		t.rng.Shuffle(len(shuffled), func(i, j int) {
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		})

		// Try to create a group from the first minGroupSize nodes
		candidateNodes := shuffled[:t.minGroupSize]

		// Check if this exact group has been tested
		if !t.hasGroupBeenTested(candidateNodes) {
			group := &NodeGroup{
				ID:        generateGroupID(candidateNodes),
				Nodes:     candidateNodes,
				Type:      GroupTypeRecombine,
				Status:    GroupStatusPending,
				CreatedAt: t.now(),
			}

			t.registerGroup(group)
			groups = append(groups, group)

			// Mark these nodes as used
			usedNodes.Add(candidateNodes...)
		}
	}

	// Collect unused nodes
	unusedUnknown := make([]string, 0)
	for _, node := range unknownNodes {
		if !usedNodes.Contains(node) {
			unusedUnknown = append(unusedUnknown, node)
		}
	}

	return groups, unusedUnknown
}

func (t *Tracker) isDiverging() bool {
	if len(t.phases) < 3 {
		return false
	}

	// Check if max group size is declining for last 3 phases
	maxSizes := make([]int, 0, 3)
	for i := len(t.phases) - 3; i < len(t.phases); i++ {
		maxSize := 0
		for _, g := range t.phases[i].Groups {
			if len(g.Nodes) > maxSize {
				maxSize = len(g.Nodes)
			}
		}
		maxSizes = append(maxSizes, maxSize)
	}

	// Check if strictly decreasing, but only if there are no passed groups in the last phase
	// This avoids incorrectly flagging divergence when we are successfully isolating nodes
	lastPhase := t.phases[len(t.phases)-1]
	_, passedGroups := lastPhase.Results()

	if len(passedGroups) == 0 && maxSizes[0] >= maxSizes[1] && maxSizes[1] >= maxSizes[2] {
		return true
	}

	return false
}

func allowListNodesInGroups(allowedNodes []string, groups []*NodeGroup) []*NodeGroup {
	nodeSet := NewSet(allowedNodes...)

	restricted := make([]*NodeGroup, 0)
	for _, g := range groups {
		filteredNodes := make([]string, 0)
		for _, n := range g.Nodes {
			if nodeSet.Contains(n) {
				filteredNodes = append(filteredNodes, n)
			}
		}
		if len(filteredNodes) > 0 {
			newGroup := *g
			newGroup.Nodes = filteredNodes
			restricted = append(restricted, &newGroup)
		}
	}
	return restricted
}

func (t *Tracker) failNodes(nodeReasons map[string]string) {
	for node, reason := range wfutil.Iterate(nodeReasons) {
		nr := t.nodeResults[node]
		nr.PermanentFailureReason = reason
		t.nodeResults[node] = nr
	}
}

// generateGroupID creates a deterministic ID based on the sorted nodes
func generateGroupID(nodes []string) string {
	// Sort nodes for consistent hashing
	sorted := make([]string, len(nodes))
	copy(sorted, nodes)
	sort.Strings(sorted)

	// Create a string representation
	content := strings.Join(sorted, ",")

	// Hash it
	hash := sha256.Sum256([]byte(content))

	// Return first 8 chars of hex for readability
	return hex.EncodeToString(hash[:])[:8]
}

// hasGroupBeenTested checks if a group with these exact nodes has already been created
func (t *Tracker) hasGroupBeenTested(nodes []string) bool {
	groupID := generateGroupID(nodes)
	_, exists := t.allGroups[groupID]
	return exists
}

// registerGroup records that a group has been created
func (t *Tracker) registerGroup(group *NodeGroup) {
	t.allGroups[group.ID] = group
}

// isStableConfiguration checks if the current group IDs match the last stable configuration
func (t *Tracker) isStableConfiguration(currentGroupIDs []string) bool {
	if len(currentGroupIDs) != len(t.lastStableGroups) {
		return false
	}

	for i, id := range currentGroupIDs {
		if id != t.lastStableGroups[i] {
			return false
		}
	}

	return true
}

// GetResultGroups returns the final converged groups (if any)
func (t *Tracker) GetResultGroups() []*NodeGroup {
	if len(t.phases) == 0 {
		return nil
	}

	// getPhaseResult is an inline helper function that returns the passed groups and total nodes for a phase
	getPhaseResult := func(phase *Phase) ([]*NodeGroup, int) {
		passedGroups := make([]*NodeGroup, 0)
		totalNodes := 0

		for _, g := range phase.Groups {
			if g.Status == GroupStatusPassed {
				// Exclude permanently failed nodes from passed groups
				passedNodes := make([]string, 0)
				for _, node := range g.Nodes {
					if !t.isNodePermanentlyFailed(node) {
						passedNodes = append(passedNodes, node)
					}
				}

				filteredGroup := *g
				filteredGroup.Nodes = passedNodes

				passedGroups = append(passedGroups, &filteredGroup)
				totalNodes += len(filteredGroup.Nodes)
			}
		}

		return passedGroups, totalNodes
	}

	// If sieve is disabled, we only need to consider the latest phase.
	if !t.sieveEnabled {
		lastPhase := t.phases[len(t.phases)-1]
		if !lastPhase.IsComplete() {
			return nil
		}
		passedGroups, _ := getPhaseResult(lastPhase)
		if len(passedGroups) == 0 {
			return nil
		}
		return passedGroups
	}

	// If sieve is enabled, we go through all phases and find the best configuration.
	// "Best" for distributed training means:
	// 1. Prefer fewer, larger groups (ideally one)
	// 2. Among configurations with the same number of groups, prefer more total nodes

	var bestConfig []*NodeGroup
	bestScore := 0.0
	for _, phase := range t.phases {
		if !phase.IsComplete() {
			continue
		}

		passedGroups, totalNodes := getPhaseResult(phase)
		if len(passedGroups) == 0 {
			continue
		}

		// Score favors fewer groups with more nodes
		// For distributed training, one large group is better than many small ones
		avgGroupSize := float64(totalNodes) / float64(len(passedGroups))
		score := avgGroupSize * float64(totalNodes)

		if score > bestScore {
			bestConfig = passedGroups
			bestScore = score
		}
	}

	return bestConfig
}

// GetTotalYield returns the total number of nodes in converged groups
func (t *Tracker) GetTotalYield() int {
	converged := t.GetResultGroups()
	nodeSet := make(map[string]bool)

	for _, g := range converged {
		for _, node := range g.Nodes {
			nodeSet[node] = true
		}
	}

	return len(nodeSet)
}

// GetPermanentFailures returns the list of permanently failed nodes
func (t *Tracker) GetPermanentFailures() []string {
	var failed []string
	for node, nr := range wfutil.Iterate(t.nodeResults) {
		if nr.PermanentFailureReason != "" {
			failed = append(failed, node)
		}
	}

	return failed
}

// ReasonNodeGroup groups nodes by a shared reason string.
type ReasonNodeGroup struct {
	Reason string
	Nodes  []string
}

// GetFailureReasonGroups returns permanently failed nodes grouped by failure reason.
// Both the groups (sorted by reason) and the nodes within each group (sorted by name) are
// returned in deterministic order.
func (t *Tracker) GetFailureReasonGroups() []ReasonNodeGroup {
	byReason := make(map[string][]string)
	for node, nr := range wfutil.Iterate(t.nodeResults) {
		if nr.PermanentFailureReason != "" {
			byReason[nr.PermanentFailureReason] = append(byReason[nr.PermanentFailureReason], node)
		}
	}
	groups := make([]ReasonNodeGroup, 0, len(byReason))
	for reason, nodes := range wfutil.Iterate(byReason) {
		sort.Strings(nodes)
		groups = append(groups, ReasonNodeGroup{Reason: reason, Nodes: nodes})
	}
	return groups
}

func (t *Tracker) constructFixedGroupsPhase(phaseNodes []string) *Phase {
	// Fixed phase
	if t.currentPhaseNumber < len(t.fixedGroupStrategies) {
		strat := t.fixedGroupStrategies[t.currentPhaseNumber]
		groupsToTest, permanentFailReasons := strat.GroupNodes(phaseNodes, t.minGroupSize)

		t.failNodes(permanentFailReasons)

		// If no groups could be formed, return empty phase
		if len(groupsToTest) == 0 {
			return NewPhase(t.now, t.currentPhaseNumber+1, []*NodeGroup{})
		}

		// register group for deduplication, but do not check duplicated groups
		// in fixed group phase construction
		for _, g := range groupsToTest {
			t.registerGroup(g)
		}

		var name string
		if t.currentPhaseNumber < len(t.fixedPhaseNames) {
			name = t.fixedPhaseNames[t.currentPhaseNumber]
		} else {
			name = fmt.Sprintf("Unnamed Phase %d", t.currentPhaseNumber+1)
		}

		return NewPhase(t.now, t.currentPhaseNumber+1, groupsToTest, WithName(name))
	}

	// If there's no fixed phase for this number, return empty phase
	return NewPhase(t.now, t.currentPhaseNumber+1, []*NodeGroup{}, WithName(fmt.Sprintf("Unnamed Phase %d", t.currentPhaseNumber+1)))
}

// UpdateFailureCounts should be called after a phase completes to track node failures
func (t *Tracker) UpdateFailureCounts(phase *Phase) {
	for _, group := range phase.Groups {
		if group.Status == GroupStatusFailed {
			for _, node := range group.Nodes {
				nr := t.nodeResults[node]
				nr.FailureCount++
				if nr.PermanentFailureReason == "" && t.maxNodeFailures > 0 && nr.FailureCount >= t.maxNodeFailures {
					nr.PermanentFailureReason = "node was in too many failed groups"
				}
				t.nodeResults[node] = nr
			}
		}
	}

	for nodeID, result := range wfutil.Iterate(phase.NodeResults) {
		if result.PermanentFailureReason != "" {
			nr := t.nodeResults[nodeID]
			nr.PermanentFailureReason = result.PermanentFailureReason
			t.nodeResults[nodeID] = nr
		}
	}
}

func (t *Tracker) isNodePermanentlyFailed(node string) bool {
	nr, ok := t.nodeResults[node]
	return ok && nr.PermanentFailureReason != ""
}

// GetBestConfiguration returns the best configuration found so far
func (t *Tracker) GetBestConfiguration() ([]*NodeGroup, int) {
	var bestConfig []*NodeGroup
	bestTotalNodes := 0

	for _, phase := range t.phases {
		if !phase.IsComplete() {
			continue
		}

		passedGroups := make([]*NodeGroup, 0)
		totalNodes := 0

		for _, g := range phase.Groups {
			if g.Status == GroupStatusPassed {
				passedGroups = append(passedGroups, g)
				totalNodes += len(g.Nodes)
			}
		}

		// Prefer single large groups for distributed training
		if len(passedGroups) == 1 && totalNodes > bestTotalNodes {
			bestConfig = passedGroups
			bestTotalNodes = totalNodes
		} else if len(passedGroups) > 0 && totalNodes > bestTotalNodes {
			bestConfig = passedGroups
			bestTotalNodes = totalNodes
		}
	}

	return bestConfig, bestTotalNodes
}

// collectUnmergedPassedGroups collects all passed groups that haven't been part of a successful merge
// This includes groups from the current phase and previous phases
func (t *Tracker) collectUnmergedPassedGroups(currentPhasePassed []*NodeGroup) []*NodeGroup {
	// Start with passed groups from current phase
	unmergedGroups := make([]*NodeGroup, 0)
	unmergedGroups = append(unmergedGroups, currentPhasePassed...)

	// Track which nodes are already accounted for in the current phase
	nodesInUse := NewSet[string]()
	for _, g := range currentPhasePassed {
		for _, node := range g.Nodes {
			nodesInUse.Add(node)
		}
	}

	// Look through previous phases for passed groups that:
	// 1. Don't contain any nodes already in use in the current phase
	// 2. Haven't been merged into a larger group in any phase
	for i := len(t.phases) - 2; i >= 0; i-- { // Start from second-to-last phase
		phase := t.phases[i]
		if !phase.IsComplete() {
			continue
		}

		for _, g := range phase.Groups {
			if g.Status != GroupStatusPassed {
				continue
			}

			// Check if any nodes are already in use in current phase
			hasConflict := false
			for _, node := range g.Nodes {
				if nodesInUse.Contains(node) {
					hasConflict = true
					break
				}
			}

			// If there's a conflict, check if this group has been merged into
			// one of the current phase's groups
			if hasConflict {
				continue
			}

			// No conflict - this group can be included
			unmergedGroups = append(unmergedGroups, g)
			// Mark nodes as in use
			for _, node := range g.Nodes {
				nodesInUse.Add(node)
			}
		}
	}

	return unmergedGroups
}

// GetPhases returns the list of phases
func (t *Tracker) GetPhases() []*Phase {
	return append([]*Phase(nil), t.phases...)
}

// GetNodeCount returns the total number of candidate nodes the tracker was initialized with.
func (t *Tracker) GetNodeCount() int {
	return len(t.nodes)
}

// GetAllNodes returns a copy of the full list of candidate nodes the tracker was initialized with.
func (t *Tracker) GetAllNodes() []string {
	return append([]string(nil), t.nodes...)
}

// IsInFinalPhase reports whether the passed node count is meaningful to show.
// For sieve mode this is always true. For fixed phases, it's true once we've reached the last fixed phase.
func (t *Tracker) IsInFinalPhase() bool {
	if t.sieveEnabled {
		return true
	}
	n := len(t.fixedGroupStrategies)
	return n == 0 || len(t.phases) >= n
}

// GetNodeResults returns the node results
func (t *Tracker) GetNodeResults() map[string]NodeResult {
	results := make(map[string]NodeResult, len(t.nodeResults))
	for k, v := range wfutil.Iterate(t.nodeResults) {
		results[k] = v
	}
	return results
}
