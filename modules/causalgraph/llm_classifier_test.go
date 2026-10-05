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
	"strings"
	"testing"
)

func TestBuildPromptBatchesWithOptions(t *testing.T) {
	options := defaultPromptOptions()

	t.Run("single batch preserves order", func(t *testing.T) {
		targets := []*CallTreeNode{
			{FunctionName: "func_a", CallSeqID: 1},
			{FunctionName: "func_b", CallSeqID: 2},
			{FunctionName: "func_c", CallSeqID: 3},
		}
		got := buildPromptBatchesWithOptions(targets, options)
		if len(got) != 1 || len(got[0]) != 3 {
			t.Fatalf("buildPromptBatchesWithOptions returned %#v", got)
		}
		for i, target := range got[0] {
			if target.CallSeqID != i+1 {
				t.Fatalf("batch order = seq %d at index %d, want %d", target.CallSeqID, i, i+1)
			}
		}
	})

	t.Run("splits large inputs", func(t *testing.T) {
		targets := []*CallTreeNode{
			{
				FunctionName:  "func_a",
				CallSeqID:     1,
				CallEventData: []byte(`{"details":{"args":["` + strings.Repeat("a", 9000) + `"]}}`),
			},
			{
				FunctionName:  "func_b",
				CallSeqID:     2,
				CallEventData: []byte(`{"details":{"args":["` + strings.Repeat("b", 9000) + `"]}}`),
			},
		}

		got := buildPromptBatchesWithOptions(targets, options)
		if len(got) != 2 {
			t.Fatalf("buildPromptBatchesWithOptions returned %d batches, want 2", len(got))
		}
		for i, batch := range got {
			if len(batch) != 1 {
				t.Fatalf("batch %d len=%d, want 1", i, len(batch))
			}
			prompt := buildPromptWithOptions(batch, options)
			if !strings.Contains(prompt, `"seq": `) {
				t.Fatalf("batch %d prompt missing seq: %s", i, prompt)
			}
			if len(prompt)+estimateReservedResponseBytes(len(batch)) > maxPromptPayloadBytes {
				t.Fatalf("batch %d exceeds budget: prompt=%d reserve=%d max=%d", i, len(prompt), estimateReservedResponseBytes(len(batch)), maxPromptPayloadBytes)
			}
		}
	})
}

func TestBuildPromptWithOptions(t *testing.T) {
	parent := &CallTreeNode{FunctionName: "screen_test_sequence"}
	fixNode := &CallTreeNode{
		FunctionName:    "fix_node",
		CallSeqID:       42,
		ReturnType:      EventFunctionError,
		CallEventData:   []byte(`{"details":{"args":[{"node":"pool0-01982"}]}}`),
		ReturnEventData: []byte(`{"details":{"error":"failed to contact node"}}`),
		Parent:          parent,
		Children: []*CallTreeNode{
			{FunctionName: "inner", CallSeqID: 43, ReturnType: EventFunctionError},
		},
	}
	sshBash := &CallTreeNode{
		FunctionName:  "ssh.bash",
		CallSeqID:     44,
		CallEventData: []byte(`{"details":{"args":["node-a","sudo systemctl stop slurmd"]}}`),
		Parent:        parent,
	}
	parent.Children = []*CallTreeNode{fixNode, sshBash}
	targets := []*CallTreeNode{
		fixNode,
		sshBash,
	}

	prompt := buildPromptWithOptions(targets, defaultPromptOptions())
	for _, want := range []string{
		`"seq": 42`,
		`"function": "fix_node"`,
		`"call_path": "screen_test_sequence -> fix_node"`,
		`"return_type": "FunctionError"`,
		`"descendant_count": 1`,
		`43:inner`,
		`"next_sibling": "ssh.bash"`,
		`"subcommand": "sudo systemctl stop slurmd"`,
		`"previous_sibling": "fix_node"`,
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("buildPromptWithOptions() missing %q in %s", want, prompt)
		}
	}
}

func TestParseClassifyResponse(t *testing.T) {
	t.Run("plain json", func(t *testing.T) {
		got, err := parseClassifyResponse(`{"calls":[{"seq":1,"role":"ACTION"}]}`)
		if err != nil {
			t.Fatalf("parseClassifyResponse returned error: %v", err)
		}
		if len(got) != 1 || got[0].Role != RoleAction {
			t.Fatalf("parseClassifyResponse returned %+v", got)
		}
	})

	t.Run("json in code fence errors", func(t *testing.T) {
		if _, err := parseClassifyResponse("```json\n{\"calls\":[{\"seq\":2,\"role\":\"DIAGNOSIS\"}]}\n```"); err == nil {
			t.Fatal("parseClassifyResponse returned nil error for fenced JSON")
		}
	})

	t.Run("operational roles", func(t *testing.T) {
		got, err := parseClassifyResponse(`{"calls":[{"seq":3,"role":"COLLECTION"},{"seq":4,"role":"DECISION"}]}`)
		if err != nil {
			t.Fatalf("parseClassifyResponse returned error: %v", err)
		}
		if len(got) != 2 || got[0].Role != RoleCollection || got[1].Role != RoleDecision {
			t.Fatalf("parseClassifyResponse returned %+v", got)
		}
	})

	t.Run("invalid role errors", func(t *testing.T) {
		if _, err := parseClassifyResponse(`{"calls":[{"seq":1,"role":"NOT_A_ROLE"}]}`); err == nil {
			t.Fatal("parseClassifyResponse returned nil error for invalid role")
		}
	})

	t.Run("invalid json errors", func(t *testing.T) {
		_, err := parseClassifyResponse(`{"calls":[`)
		if err == nil {
			t.Fatal("parseClassifyResponse returned nil error for invalid json")
		}
	})
}
