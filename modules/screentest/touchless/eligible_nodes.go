// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The eligible-nodes adapter: which nodes an operator scoped this pipeline
// to, read from the pipeline store and translated into the placement
// wrapper's contract
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// pipelineEligibility implements EligibleNodesCapability over the pipeline
// store's per-scope filter, for the one scope it is built for; it keeps its
// first read, so a mid-tick change lands whole on the next read
type pipelineEligibility struct {
	screentest screentestModule
	scope      pipeline.ResolvedScope

	read  bool
	value eligibleNodes
}

func newPipelineEligibility(module screentestModule, scope pipeline.ResolvedScope) *pipelineEligibility {
	return &pipelineEligibility{screentest: module, scope: scope}
}

// EligibleNodes reports the scope: an unscoped pipeline reads an empty
// population, "*" opens the whole one, anything else narrows it. A cleared
// scope reads as never set: the store records a clear as its no-match sentinel
func (p *pipelineEligibility) EligibleNodes(ctx workflow.Context) (eligibleNodes, error) {
	if p.read {
		return p.value, nil
	}
	result, err := p.screentest.GetPipelineEligibleNodesFilter(ctx, pipeline.GetPipelineEligibleNodesFilterArgs{Scope: p.scope.Scope()})
	if err != nil {
		return eligibleNodes{}, fmt.Errorf("read eligible-node filter for %s/%s: %w", p.scope.Scope().ScriptName, p.scope.Scope().EntrypointName, err)
	}
	if result == nil {
		return eligibleNodes{}, fmt.Errorf("eligible-node filter read returned no result; refusing a producer bug")
	}
	var filter string
	kind := eligibleNone
	switch result.NodeIDFilter {
	case "", pipeline.PipelineEligibleNodesFilterNoMatch:
	case pipeline.PipelineEligibleNodesFilterAllObserved:
		kind = eligibleAll
	default:
		filter, kind = result.NodeIDFilter, eligibleNamed
	}
	if p.value, err = resolveEligibleNodes(filter, kind); err != nil {
		return eligibleNodes{}, err
	}
	p.read = true
	return p.value, nil
}

// resolveEligibleNodes expands a narrowing filter the way the store validates
// it: node-list syntax names its nodes exactly, a lone name is one name
// matched as a substring
func resolveEligibleNodes(filter string, kind eligibleScope) (eligibleNodes, error) {
	scope := eligibleNodes{kind: kind}
	if kind != eligibleNamed {
		return scope, nil
	}
	var err error
	if scope.names, scope.exactNames, err = pipeline.ExpandPipelineEligibleNodeFilter(filter); err != nil {
		return eligibleNodes{}, fmt.Errorf("eligible-node filter %q: %w", filter, err)
	}
	return scope, nil
}

// matcher says which hostnames the scope admits, for a platform that cannot
// filter its read: a listed scope matches its names exactly, a lone name as a
// substring
func (s eligibleNodes) matcher() (func(hostname string) bool, error) {
	if s.kind != eligibleNamed {
		return func(string) bool { return true }, nil
	}
	match, err := pipeline.EligibleQuery(s.names, s.exactNames)
	if err != nil {
		return nil, err
	}
	if match.Substring != nil {
		return match.Substring.Matches, nil
	}
	// a set, since scanning the list per hostname costs scope size times hall size
	listed := make(map[string]bool, len(match.Exact))
	for _, hostname := range match.Exact {
		listed[hostname] = true
	}
	return func(hostname string) bool { return listed[hostname] }, nil
}
