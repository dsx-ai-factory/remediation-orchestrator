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
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// baselineCorpusBatches is the measured batch layout, by call sequence ID, that
// buildPromptBatchesWithOptions produces for baselineBatchCorpus.
var baselineCorpusBatches = [][]int{
	{10, 20, 30, 40, 50, 60},
	{70, 80, 90, 100},
}

// baselineBatchCorpus is a fixed corpus of synthetic targets sized so the greedy
// batcher has to split it. The argument padding is deliberate: the payload
// budget is only observable when the corpus straddles it.
func baselineBatchCorpus() []*CallTreeNode {
	names := []string{
		"beta_check", "gamma_repair", "delta_verify", "epsilon_collect", "zeta_parse",
		"eta_decide", "theta_notify", "iota_finish", "kappa_probe", "lambda_close",
	}
	padding := strings.Repeat("x", 1200)
	parent := &CallTreeNode{FunctionName: "alpha_entry", CallSeqID: 1}
	targets := make([]*CallTreeNode, 0, len(names))
	for i, name := range names {
		targets = append(targets, &CallTreeNode{
			FunctionName:  name,
			CallSeqID:     10 * (i + 1),
			ReturnType:    EventFunctionReturn,
			CallEventData: json.RawMessage(`{"details":{"args":["` + padding + `"]}}`),
			Parent:        parent,
		})
	}
	parent.Children = targets
	return targets
}

func TestCharacterizeClassifyPromptTemplate(t *testing.T) {
	if err := validateClassifyPromptTemplate(classifyPrompt); err != nil {
		t.Fatalf("the default classifyPrompt is invalid: %v", err)
	}
	if !strings.HasSuffix(classifyPrompt, "%s") {
		t.Error("classifyPrompt does not end with the target-list verb")
	}
}

// promptRoleNames returns the role names the ROLES block of prompt declares.
// The names are parsed out of the prompt text at run time on purpose: a literal
// list here would be one more measured constant to restate on every reword,
// whereas parsing survives any rewrite of the block that keeps its shape.
func promptRoleNames(t *testing.T, prompt string) []string {
	t.Helper()
	const rolesHeader = "ROLES (use exactly these values):\n"
	start := strings.Index(prompt, rolesHeader)
	if start < 0 {
		t.Fatalf("prompt has no %q header, so its role list cannot be compared with validRoles", strings.TrimSpace(rolesHeader))
	}
	block := prompt[start+len(rolesHeader):]
	if end := strings.Index(block, "\n\n"); end >= 0 {
		block = block[:end]
	}

	names := make([]string, 0, len(validRoles))
	for _, line := range strings.Split(block, "\n") {
		entry, ok := strings.CutPrefix(line, "- ")
		if !ok {
			continue
		}
		name, _, ok := strings.Cut(entry, ":")
		if !ok {
			t.Errorf("role entry %q does not name a role before its description", line)
			continue
		}
		names = append(names, name)
	}
	return names
}

func TestCharacterizePromptRolesMatchValidRoles(t *testing.T) {
	declared := promptRoleNames(t, classifyPrompt)
	slices.Sort(declared)
	unique := slices.Compact(slices.Clone(declared))
	if len(unique) != len(declared) {
		t.Errorf("prompt role lines = %v, want each role declared exactly once", declared)
	}

	accepted := slices.Sorted(maps.Keys(validRoles))
	if reflect.DeepEqual(unique, accepted) {
		return
	}
	// The two directions fail differently, so name them separately. A role the
	// prompt offers but validRoles rejects makes every response using it a
	// parse error; a validRoles entry with no prompt line is a role the model
	// is never told it may use, and nothing downstream notices either.
	for _, name := range unique {
		if !validRoles[name] {
			t.Errorf("the prompt declares role %q, which validRoles rejects", name)
		}
	}
	for _, name := range accepted {
		if !slices.Contains(unique, name) {
			t.Errorf("validRoles accepts role %q, which no prompt line declares", name)
		}
	}
	t.Fatalf("prompt roles = %v, want the validRoles key set %v", unique, accepted)
}

func TestCharacterizePromptPayloadBudget(t *testing.T) {
	if maxPromptPayloadBytes != 16000 {
		t.Errorf("maxPromptPayloadBytes = %d, want measured baseline 16000", maxPromptPayloadBytes)
	}
	if got := estimateReservedResponseBytes(0); got != 512 {
		t.Errorf("estimateReservedResponseBytes(0) = %d, want 512", got)
	}
	if got := estimateReservedResponseBytes(4); got != 512+4*128 {
		t.Errorf("estimateReservedResponseBytes(4) = %d, want %d", got, 512+4*128)
	}
}

func TestCharacterizePromptBatchBoundaries(t *testing.T) {
	corpus := baselineBatchCorpus()
	options := defaultPromptOptions()

	batches := buildPromptBatchesWithOptions(corpus, options)
	got := make([][]int, 0, len(batches))
	for _, batch := range batches {
		seqs := make([]int, 0, len(batch))
		for _, target := range batch {
			seqs = append(seqs, target.CallSeqID)
		}
		got = append(got, seqs)
	}
	if !reflect.DeepEqual(got, baselineCorpusBatches) {
		t.Fatalf("batch layout = %v, want measured baseline %v", got, baselineCorpusBatches)
	}

	// The batcher is greedy, so each batch must fit the budget and every batch
	// but the last must be full: one more target would not have fit.
	for i, batch := range batches {
		if charged := len(buildPromptWithOptions(batch, options)) + estimateReservedResponseBytes(len(batch)); charged > maxPromptPayloadBytes {
			t.Errorf("batch %d charges %d bytes, over the %d budget", i, charged, maxPromptPayloadBytes)
		}
		if i == len(batches)-1 {
			continue
		}
		overfull := append(append([]*CallTreeNode(nil), batch...), batches[i+1][0])
		if charged := len(buildPromptWithOptions(overfull, options)) + estimateReservedResponseBytes(len(overfull)); charged <= maxPromptPayloadBytes {
			t.Errorf("batch %d plus one more target charges %d bytes, which fits the %d budget, so the split is not tight", i, charged, maxPromptPayloadBytes)
		}
	}
}
