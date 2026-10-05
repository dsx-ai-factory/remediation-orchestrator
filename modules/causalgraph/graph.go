// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package causalgraph

import "sort"

type graphStitcher struct {
	graph CausalGraph

	last             *CausalGraphNode
	trigger          *CausalGraphNode
	diagnosis        *CausalGraphNode
	precheck         *CausalGraphNode
	action           *CausalGraphNode
	fix              *CausalGraphNode
	validation       *CausalGraphNode
	failedValidation *CausalGraphNode
	escalation       *CausalGraphNode
	postEscalation   *CausalGraphNode
}

// stitchGraph is function-name blind; roles and inferred outcomes drive edges.
func stitchGraph(inputNodes []CausalGraphNode) CausalGraph {
	nodes := make([]CausalGraphNode, 0, len(inputNodes))
	for _, node := range inputNodes {
		if node.Role == RoleNoise {
			continue
		}
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].SeqID < nodes[j].SeqID })

	stitcher := graphStitcher{graph: CausalGraph{Nodes: nodes}}
	for i := range stitcher.graph.Nodes {
		stitcher.accept(&stitcher.graph.Nodes[i])
	}
	return stitcher.graph
}

func restitchGraphEdges(graph CausalGraph) CausalGraph {
	subgraphs := graph.Subgraphs
	graph = stitchGraph(graph.Nodes)
	graph.Subgraphs = subgraphs
	return graph
}

func (s *graphStitcher) accept(curr *CausalGraphNode) {
	if curr.Role == RoleTrigger {
		s.resetEpisode(curr)
		return
	}

	parent := s.parentFor(curr)
	if parent != nil {
		s.addEdge(parent, curr)
	}
	s.recordAnchor(curr)
}

func (s *graphStitcher) addEdge(parent, curr *CausalGraphNode) {
	s.graph.Edges = append(s.graph.Edges, CausalEdge{
		FromSeq:  parent.SeqID,
		ToSeq:    curr.SeqID,
		EdgeType: edgeTypeFor(parent, curr),
	})
}

func (s *graphStitcher) resetEpisode(trigger *CausalGraphNode) {
	s.last = trigger
	s.trigger = trigger
	s.diagnosis = nil
	s.precheck = nil
	s.action = nil
	s.fix = nil
	s.validation = nil
	s.failedValidation = nil
	s.escalation = nil
	s.postEscalation = nil
}

func (s *graphStitcher) parentFor(curr *CausalGraphNode) *CausalGraphNode {
	switch curr.Role {
	case RoleDiagnosis:
		return s.parentForDiagnosis()
	case RolePrecheck:
		return s.parentForPrecheck()
	case RoleAction, RoleCollection, RoleParsing, RoleDecision:
		return s.parentForActionOrOperational()
	case RoleFix:
		return s.parentForFix()
	case RoleValidation:
		return s.parentForValidation()
	case RoleEscalation:
		return s.parentForEscalation()
	case RolePostEscalation:
		return s.parentForPostEscalation()
	case RoleTerminal:
		return s.parentForTerminal()
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForDiagnosis() *CausalGraphNode {
	if s.failedValidation != nil {
		return s.failedValidation
	}
	if s.last != nil {
		return s.last
	}
	return s.trigger
}

func (s *graphStitcher) parentForPrecheck() *CausalGraphNode {
	switch {
	case s.failedValidation != nil:
		return s.failedValidation
	case s.last != nil && (s.last.Role == RolePrecheck || s.last.Role == RoleAction || s.last.Role == RolePostEscalation || s.last.Role == RoleEscalation):
		return s.last
	case s.diagnosis != nil:
		return s.diagnosis
	case s.trigger != nil:
		return s.trigger
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForActionOrOperational() *CausalGraphNode {
	if s.failedValidation != nil {
		return s.failedValidation
	}
	if s.last != nil {
		return s.last
	}
	return s.trigger
}

func (s *graphStitcher) parentForFix() *CausalGraphNode {
	anchor := newestNode(s.precheck, s.diagnosis, s.action, s.postEscalation)
	switch {
	case s.failedValidation != nil:
		return s.failedValidation
	case s.newer(anchor, s.fix):
		return anchor
	case s.fix != nil && s.fix.InferredOutcome == InferredOutcomeFail:
		return s.fix
	case s.trigger != nil:
		return s.trigger
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForValidation() *CausalGraphNode {
	anchor := newestNode(s.action, s.postEscalation, s.escalation)
	switch {
	case s.newer(s.fix, s.validation):
		return s.fix
	case s.newer(anchor, s.validation):
		return anchor
	case s.validation != nil && s.validation.InferredOutcome == InferredOutcomeFail:
		return s.validation
	case s.precheck != nil:
		return s.precheck
	case s.diagnosis != nil:
		return s.diagnosis
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForEscalation() *CausalGraphNode {
	switch {
	case s.last != nil && (s.last.Role == RoleEscalation || s.last.Role == RolePostEscalation || s.last.Role == RoleAction):
		return s.last
	case s.failedValidation != nil:
		return s.failedValidation
	case s.fix != nil && s.fix.InferredOutcome == InferredOutcomeFail:
		return s.fix
	case s.precheck != nil && s.precheck.InferredOutcome == InferredOutcomeFail:
		return s.precheck
	case s.diagnosis != nil:
		return s.diagnosis
	case s.trigger != nil:
		return s.trigger
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForPostEscalation() *CausalGraphNode {
	switch {
	case s.newer(s.failedValidation, s.escalation):
		return s.failedValidation
	case s.lastFailedNonTrigger():
		return s.last
	case s.escalation != nil:
		return s.escalation
	default:
		return s.last
	}
}

func (s *graphStitcher) parentForTerminal() *CausalGraphNode {
	if s.last != nil {
		return s.last
	}
	return s.trigger
}

func edgeTypeFor(parent, curr *CausalGraphNode) string {
	if parent == nil || curr == nil {
		return ""
	}
	if curr.Role == RoleValidation && parent.Role == RoleFix && parent.InferredOutcome != InferredOutcomeFail {
		return EdgeValidatedBy
	}
	if curr.Role == RoleTerminal && curr.InferredOutcome == InferredOutcomeFail && parent.Role != RoleTrigger {
		return EdgeFailedThen
	}
	if edgeType, ok := failedTransitionEdge(parent, curr); ok {
		return edgeType
	}
	return pickEdgeType(parent.Role, parent.InferredOutcome, curr.Role)
}

func failedTransitionEdge(parent, curr *CausalGraphNode) (string, bool) {
	if parent.Role == RoleTrigger || parent.InferredOutcome != InferredOutcomeFail || curr.Role == RoleEscalation {
		return "", false
	}
	switch curr.Role {
	case RoleDiagnosis, RolePrecheck, RoleAction,
		RoleCollection, RoleParsing, RoleDecision,
		RoleFix, RoleValidation, RolePostEscalation, RoleTerminal:
		return EdgeFailedThen, true
	default:
		return "", false
	}
}

func (s *graphStitcher) recordAnchor(curr *CausalGraphNode) {
	s.last = curr
	switch curr.Role {
	case RoleDiagnosis:
		s.diagnosis = curr
	case RolePrecheck:
		s.precheck = curr
	case RoleAction:
		s.action = curr
	case RoleFix:
		s.fix = curr
		s.failedValidation = nil
	case RoleValidation:
		s.validation = curr
		switch curr.InferredOutcome {
		case InferredOutcomeFail:
			s.failedValidation = curr
		case InferredOutcomeSuccess:
			s.failedValidation = nil
		}
	case RoleEscalation:
		s.escalation = curr
		s.failedValidation = nil
	case RolePostEscalation:
		s.postEscalation = curr
		s.failedValidation = nil
	}
}

func (s *graphStitcher) newer(candidate, baseline *CausalGraphNode) bool {
	if candidate == nil {
		return false
	}
	return baseline == nil || candidate.SeqID > baseline.SeqID
}

func (s *graphStitcher) lastFailedNonTrigger() bool {
	return s.last != nil && s.last.Role != RoleTrigger && s.last.InferredOutcome == InferredOutcomeFail
}

func newestNode(nodes ...*CausalGraphNode) *CausalGraphNode {
	var newest *CausalGraphNode
	for _, node := range nodes {
		if node == nil {
			continue
		}
		if newest == nil || node.SeqID > newest.SeqID {
			newest = node
		}
	}
	return newest
}

func pickEdgeType(prevRole, prevInferredOutcome, currRole string) string {
	switch prevRole {
	case RoleTrigger:
		return EdgeCaused

	case RoleDiagnosis:
		switch currRole {
		case RolePrecheck, RoleFix:
			return EdgeAttempted
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			return EdgeCaused
		}
		return EdgeThen

	case RolePrecheck:
		switch currRole {
		case RoleFix, RoleValidation:
			return EdgeAttempted
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			return EdgeCaused
		}
		return EdgeThen

	case RoleFix:
		switch currRole {
		case RoleValidation, RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			if prevInferredOutcome == InferredOutcomeSuccess {
				return EdgeValidatedBy
			}
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleFix, RoleDiagnosis, RolePrecheck, RoleAction, RoleCollection, RoleParsing, RoleDecision:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		}
		return EdgeThen

	case RoleValidation:
		switch currRole {
		case RoleDiagnosis, RolePrecheck, RoleAction, RoleCollection, RoleParsing, RoleDecision, RoleFix, RolePostEscalation:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			if prevInferredOutcome == InferredOutcomeSuccess {
				return EdgeValidatedBy
			}
		}
		return EdgeThen

	case RoleAction:
		switch currRole {
		case RolePrecheck, RoleFix:
			return EdgeAttempted
		case RoleValidation:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			if prevInferredOutcome == InferredOutcomeSuccess {
				return EdgeValidatedBy
			}
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		}
		return EdgeThen

	case RoleCollection:
		switch currRole {
		case RoleValidation:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			if prevInferredOutcome == InferredOutcomeSuccess {
				return EdgeValidatedBy
			}
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		}
		return EdgeThen

	case RoleParsing:
		switch currRole {
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		}
		return EdgeThen

	case RoleDecision:
		switch currRole {
		case RoleTerminal:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
		case RoleAction, RoleFix:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			return EdgeAttempted
		case RoleEscalation:
			return EdgeEscalatedTo
		}
		return EdgeThen

	case RoleEscalation:
		switch currRole {
		case RoleDiagnosis, RolePrecheck, RoleFix, RoleValidation:
			return EdgeResolvedVia
		case RoleTerminal:
			return EdgeCaused
		}
		return EdgeThen

	case RolePostEscalation:
		switch currRole {
		case RoleFix:
			return EdgeAttempted
		case RoleValidation:
			if prevInferredOutcome == InferredOutcomeFail {
				return EdgeFailedThen
			}
			return EdgeThen
		case RoleEscalation:
			return EdgeEscalatedTo
		case RoleTerminal:
			return EdgeCaused
		}
		return EdgeThen
	}
	return EdgeThen
}
