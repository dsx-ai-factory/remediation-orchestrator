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

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

const (
	defaultLLMCapability    = "standard"
	defaultRoleCacheMinHits = 3
	maxRepairResponseBytes  = 2000
)

type classifier struct {
	llm              *llm.Module
	llmCapability    string
	callPathDepth    int
	roleCacheMinHits int
	promptTemplate   string
	chat             func(context.Context, llm.ChatArgs) (*llm.ChatResult, error)
}

type classifierOption func(*classifier)

func newClassifier(llmModule *llm.Module, llmCapability string, options ...classifierOption) *classifier {
	if llmCapability == "" {
		llmCapability = defaultLLMCapability
	}
	classifier := &classifier{
		llm:              llmModule,
		llmCapability:    llmCapability,
		callPathDepth:    defaultCallPathDepth,
		roleCacheMinHits: defaultRoleCacheMinHits,
		promptTemplate:   classifyPrompt,
	}
	for _, option := range options {
		option(classifier)
	}
	return classifier
}

func withClassifierCallPathDepth(depth int) classifierOption {
	return func(classifier *classifier) {
		if depth > 0 {
			classifier.callPathDepth = depth
		}
	}
}

func withClassifyPromptTemplate(template string) classifierOption {
	return func(classifier *classifier) {
		if template != "" {
			classifier.promptTemplate = template
		}
	}
}

func withRoleCacheMinHits(minHits int) classifierOption {
	return func(classifier *classifier) {
		if minHits > 0 {
			classifier.roleCacheMinHits = minHits
		}
	}
}

func (c *classifier) classifyTargets(ctx context.Context, targets []*CallTreeNode, roleCache map[roleIdentity]string) ([]CausalGraphNode, error) {
	if len(targets) == 0 {
		return nil, nil
	}

	plan := c.planClassifications(targets, roleCache)
	if len(plan.representatives) == 0 {
		return sortNodesBySeq(plan.nodes), nil
	}
	if c.llm == nil && c.chat == nil {
		return nil, fmt.Errorf("llm not configured and %d uncached targets remain", len(plan.representatives))
	}

	for _, batch := range buildPromptBatchesWithOptions(plan.representatives, c.promptOptions()) {
		llmBySeq, err := c.classifyBatch(ctx, batch)
		if err != nil {
			return nil, err
		}
		for _, t := range batch {
			item := llmBySeq[t.CallSeqID]
			for _, occurrence := range plan.uncachedByIdentity[plan.identityByTarget[t]] {
				plan.nodes = append(plan.nodes, c.makeNode(occurrence, item.Role, "llm"))
			}
		}
	}
	return sortNodesBySeq(plan.nodes), nil
}

type classificationPlan struct {
	nodes              []CausalGraphNode
	uncachedByIdentity map[roleIdentity][]*CallTreeNode
	identityByTarget   map[*CallTreeNode]roleIdentity
	representatives    []*CallTreeNode
}

func (c *classifier) planClassifications(targets []*CallTreeNode, roleCache map[roleIdentity]string) classificationPlan {
	plan := classificationPlan{
		uncachedByIdentity: make(map[roleIdentity][]*CallTreeNode),
		identityByTarget:   make(map[*CallTreeNode]roleIdentity),
	}
	for _, target := range targets {
		identity := roleIdentityForTarget(target, c.effectiveCallPathDepth())
		if identity.empty() {
			continue
		}
		if isAgentToolFunction(target.FunctionName) {
			identity.CallPath = fmt.Sprintf("%s#%d", identity.CallPath, target.CallSeqID)
		}
		if identity.cacheable() {
			if role, ok := roleCache[identity]; ok {
				plan.nodes = append(plan.nodes, c.makeNode(target, role, "cache"))
				continue
			}
		}

		plan.identityByTarget[target] = identity
		if _, ok := plan.uncachedByIdentity[identity]; !ok {
			plan.representatives = append(plan.representatives, target)
		}
		plan.uncachedByIdentity[identity] = append(plan.uncachedByIdentity[identity], target)
	}
	return plan
}

func (c *classifier) classifyBatch(ctx context.Context, batch []*CallTreeNode) (map[int]classifyItem, error) {
	prompt := buildPromptWithOptions(batch, c.promptOptions())
	resp, err := c.chatLLM(ctx, c.classificationChatArgs(prompt))
	if err != nil {
		return nil, fmt.Errorf("llm classification call: %w", err)
	}
	llmBySeq, err := parseAndIndexClassifyResponse(resp.Response, batch)
	if err == nil {
		return llmBySeq, nil
	}

	repairResp, repairErr := c.chatLLM(ctx, c.classificationChatArgs(repairPrompt(prompt, resp.Response, err)))
	if repairErr != nil {
		return nil, fmt.Errorf("llm classification repair call after parse/validation error %q: %w", err, repairErr)
	}
	llmBySeq, repairParseErr := parseAndIndexClassifyResponse(repairResp.Response, batch)
	if repairParseErr != nil {
		return nil, fmt.Errorf("parse llm classification response: %w; repair retry failed: %v", err, repairParseErr)
	}
	return llmBySeq, nil
}

func (c *classifier) chatLLM(ctx context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
	if c.chat != nil {
		return c.chat(ctx, args)
	}
	return c.llm.Chat(ctx, args)
}

func (c *classifier) classificationChatArgs(prompt string) llm.ChatArgs {
	return llm.ChatArgs{
		Messages:   []llm.Message{{Role: "user", Content: prompt}},
		CallerName: "causalgraph.classifyTargets",
		Capability: c.llmCapability,
	}
}

func parseAndIndexClassifyResponse(response string, expected []*CallTreeNode) (map[int]classifyItem, error) {
	items, err := parseClassifyResponse(response)
	if err != nil {
		return nil, err
	}
	return indexClassifyResponse(items, expected)
}

func repairPrompt(originalPrompt, response string, parseErr error) string {
	return fmt.Sprintf(`%s

The previous response could not be used.
Error: %v
Previous response, truncated:
%s

Return the same JSON schema only. Do not include markdown or explanation.`, originalPrompt, parseErr, truncStr(response, maxRepairResponseBytes))
}

func indexClassifyResponse(items []classifyItem, expected []*CallTreeNode) (map[int]classifyItem, error) {
	expectedSeqs := make([]int, 0, len(expected))
	expectedSet := make(map[int]bool, len(expected))
	for _, target := range expected {
		expectedSeqs = append(expectedSeqs, target.CallSeqID)
		expectedSet[target.CallSeqID] = true
	}

	bySeq := make(map[int]classifyItem, len(items))
	for _, item := range items {
		if !expectedSet[item.Seq] {
			return nil, fmt.Errorf("llm classification response included unexpected seq %d", item.Seq)
		}
		if _, exists := bySeq[item.Seq]; exists {
			return nil, fmt.Errorf("llm classification response included duplicate seq %d", item.Seq)
		}
		bySeq[item.Seq] = item
	}

	slices.Sort(expectedSeqs)
	for _, seq := range expectedSeqs {
		if _, ok := bySeq[seq]; !ok {
			return nil, fmt.Errorf("llm classification response missing seq %d", seq)
		}
	}
	return bySeq, nil
}

func sortNodesBySeq(nodes []CausalGraphNode) []CausalGraphNode {
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].SeqID < nodes[j].SeqID })
	return nodes
}

func (c *classifier) promptOptions() promptOptions {
	options := defaultPromptOptions()
	options.Template = c.effectivePromptTemplate()
	options.CallPathDepth = c.effectiveCallPathDepth()
	return options
}

func (c *classifier) effectivePromptTemplate() string {
	if c.promptTemplate == "" {
		return classifyPrompt
	}
	return c.promptTemplate
}

func (c *classifier) effectiveCallPathDepth() int {
	if c.callPathDepth > 0 {
		return c.callPathDepth
	}
	return defaultCallPathDepth
}

func (c *classifier) effectiveRoleCacheMinHits() int {
	if c.roleCacheMinHits > 0 {
		return c.roleCacheMinHits
	}
	return defaultRoleCacheMinHits
}

func (c *classifier) makeNode(t *CallTreeNode, role, classifiedBy string) CausalGraphNode {
	subcommand, _ := cacheSubcommand(t)
	return CausalGraphNode{
		SeqID:           t.CallSeqID,
		ReturnSeqID:     t.ReturnSeqID,
		Function:        t.FunctionName,
		Role:            role,
		InferredOutcome: parseInferredOutcome(t),
		ClassifiedBy:    classifiedBy,
		Subcommand:      subcommand,
		CallPath:        observedCallPath(t, c.effectiveCallPathDepth()),
	}
}
