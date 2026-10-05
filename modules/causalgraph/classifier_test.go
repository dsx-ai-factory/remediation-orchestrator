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
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/llm"
)

func newTestClassifier(chat func(context.Context, llm.ChatArgs) (*llm.ChatResult, error)) *classifier {
	classifier := newClassifier(nil, "standard")
	classifier.chat = chat
	return classifier
}

func TestIndexClassifyResponse(t *testing.T) {
	targets := []*CallTreeNode{
		{FunctionName: "func_a", CallSeqID: 1},
		{FunctionName: "func_b", CallSeqID: 2},
	}

	t.Run("success", func(t *testing.T) {
		got, err := indexClassifyResponse([]classifyItem{
			{Seq: 2, Role: RoleFix},
			{Seq: 1, Role: RoleDiagnosis},
		}, targets)
		if err != nil {
			t.Fatalf("indexClassifyResponse returned error: %v", err)
		}
		if len(got) != 2 || got[1].Role != RoleDiagnosis || got[2].Role != RoleFix {
			t.Fatalf("indexClassifyResponse returned %+v", got)
		}
	})

	t.Run("missing seq", func(t *testing.T) {
		_, err := indexClassifyResponse([]classifyItem{
			{Seq: 1, Role: RoleFix},
		}, targets)
		if err == nil || !strings.Contains(err.Error(), "missing seq 2") {
			t.Fatalf("indexClassifyResponse error=%v, want missing seq error", err)
		}
	})

	t.Run("duplicate seq", func(t *testing.T) {
		_, err := indexClassifyResponse([]classifyItem{
			{Seq: 1, Role: RoleFix},
			{Seq: 1, Role: RoleNoise},
			{Seq: 2, Role: RoleFix},
		}, targets)
		if err == nil || !strings.Contains(err.Error(), "duplicate seq 1") {
			t.Fatalf("indexClassifyResponse error=%v, want duplicate seq error", err)
		}
	})

	t.Run("unexpected seq", func(t *testing.T) {
		_, err := indexClassifyResponse([]classifyItem{
			{Seq: 1, Role: RoleFix},
			{Seq: 2, Role: RoleFix},
			{Seq: 3, Role: RoleFix},
		}, targets)
		if err == nil || !strings.Contains(err.Error(), "unexpected seq 3") {
			t.Fatalf("indexClassifyResponse error=%v, want unexpected seq error", err)
		}
	})
}

func TestClassifyTargets(t *testing.T) {
	t.Run("uses llm classifications across batches", func(t *testing.T) {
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

		callCount := 0
		classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
			callCount++
			switch {
			case strings.Contains(args.Messages[0].Content, `"seq": 1`):
				return &llm.ChatResult{Response: `{"calls":[{"seq":1,"role":"DIAGNOSIS"}]}`}, nil
			case strings.Contains(args.Messages[0].Content, `"seq": 2`):
				return &llm.ChatResult{Response: `{"calls":[{"seq":2,"role":"FIX"}]}`}, nil
			default:
				t.Fatalf("unexpected prompt: %s", args.Messages[0].Content)
				return nil, nil
			}
		})

		got, err := classifier.classifyTargets(context.Background(), targets, nil)
		if err != nil {
			t.Fatalf("ClassifyTargets returned error: %v", err)
		}
		if callCount != 2 {
			t.Fatalf("ClassifyTargets made %d llm calls, want 2", callCount)
		}
		if len(got) != 2 {
			t.Fatalf("ClassifyTargets returned %d classifications, want 2", len(got))
		}
		if got[0].ClassifiedBy != "llm" || got[1].ClassifiedBy != "llm" {
			t.Fatalf("ClassifyTargets classified_by = [%s %s], want llm", got[0].ClassifiedBy, got[1].ClassifiedBy)
		}
	})

	t.Run("deduplicates uncached functions before llm classification", func(t *testing.T) {
		targets := []*CallTreeNode{
			{FunctionName: "same_func", CallSeqID: 1},
			{FunctionName: "same_func", CallSeqID: 2},
			{FunctionName: "other_func", CallSeqID: 3},
		}

		callCount := 0
		classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
			callCount++
			prompt := args.Messages[0].Content
			if strings.Contains(prompt, `"seq": 2`) {
				t.Fatalf("duplicate function occurrence was sent to llm: %s", prompt)
			}
			return &llm.ChatResult{
				Response: `{"calls":[{"seq":1,"role":"ACTION"},{"seq":3,"role":"DIAGNOSIS"}]}`,
			}, nil
		})

		got, err := classifier.classifyTargets(context.Background(), targets, nil)
		if err != nil {
			t.Fatalf("ClassifyTargets returned error: %v", err)
		}
		if callCount != 1 {
			t.Fatalf("ClassifyTargets made %d llm calls, want 1", callCount)
		}
		if len(got) != 3 {
			t.Fatalf("ClassifyTargets returned %d classifications, want 3", len(got))
		}
		if got[0].Role != RoleAction || got[1].Role != RoleAction || got[2].Role != RoleDiagnosis {
			t.Fatalf("ClassifyTargets roles = [%s %s %s], want [ACTION ACTION DIAGNOSIS]", got[0].Role, got[1].Role, got[2].Role)
		}
	})

	t.Run("classifies agent tools per occurrence", func(t *testing.T) {
		targets := []*CallTreeNode{
			{FunctionName: "agent.tool.agent_healthcheck", CallSeqID: 1},
			{FunctionName: "agent.tool.agent_healthcheck", CallSeqID: 2},
		}

		classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
			prompt := args.Messages[0].Content
			if !strings.Contains(prompt, `"seq": 1`) || !strings.Contains(prompt, `"seq": 2`) {
				t.Fatalf("agent tool occurrences should both be sent to llm: %s", prompt)
			}
			return &llm.ChatResult{
				Response: `{"calls":[{"seq":1,"role":"DIAGNOSIS"},{"seq":2,"role":"VALIDATION"}]}`,
			}, nil
		})

		got, err := classifier.classifyTargets(context.Background(), targets, nil)
		if err != nil {
			t.Fatalf("ClassifyTargets returned error: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("ClassifyTargets returned %d classifications, want 2", len(got))
		}
		if got[0].Role != RoleDiagnosis || got[1].Role != RoleValidation {
			t.Fatalf("agent tool roles = [%s %s], want [DIAGNOSIS VALIDATION]", got[0].Role, got[1].Role)
		}
	})

	t.Run("deduplicates private helpers by observed call path", func(t *testing.T) {
		targets := []*CallTreeNode{
			{
				FunctionName: "_fetch_one_result",
				CallSeqID:    1,
				Parent:       &CallTreeNode{FunctionName: "_fetch_and_aggregate_results"},
				Children:     []*CallTreeNode{{FunctionName: "objectstore.get_file"}},
			},
			{
				FunctionName: "_fetch_one_result",
				CallSeqID:    2,
				Parent:       &CallTreeNode{FunctionName: "_fetch_and_aggregate_results"},
				Children:     []*CallTreeNode{{FunctionName: "objectstore.get_file"}},
			},
			{
				FunctionName: "_handle_slurm_node_action",
				CallSeqID:    3,
				Parent:       &CallTreeNode{FunctionName: "screentest_sequence"},
				Children:     []*CallTreeNode{{FunctionName: "slurm.drain_node"}},
			},
			{
				FunctionName: "_handle_slurm_node_action",
				CallSeqID:    4,
				Parent:       &CallTreeNode{FunctionName: "_handle_test_result"},
				Children:     []*CallTreeNode{{FunctionName: "slurm.set_slurm_state"}},
			},
		}

		callCount := 0
		classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
			callCount++
			prompt := args.Messages[0].Content
			if strings.Contains(prompt, `"seq": 2`) {
				t.Fatalf("same-context private helper duplicate should not be sent to llm: %s", prompt)
			}
			return &llm.ChatResult{
				Response: `{"calls":[{"seq":1,"role":"COLLECTION"},{"seq":3,"role":"ACTION"},{"seq":4,"role":"ACTION"}]}`,
			}, nil
		})

		got, err := classifier.classifyTargets(context.Background(), targets, nil)
		if err != nil {
			t.Fatalf("ClassifyTargets returned error: %v", err)
		}
		if callCount != 1 {
			t.Fatalf("ClassifyTargets made %d llm calls, want 1", callCount)
		}
		if len(got) != 4 {
			t.Fatalf("ClassifyTargets returned %d classifications, want 4", len(got))
		}
		if got[0].Role != RoleCollection || got[1].Role != RoleCollection || got[2].Role != RoleAction || got[3].Role != RoleAction {
			t.Fatalf("ClassifyTargets roles = [%s %s %s %s], want [COLLECTION COLLECTION ACTION ACTION]", got[0].Role, got[1].Role, got[2].Role, got[3].Role)
		}
		if got[0].CallPath != "_fetch_and_aggregate_results -> _fetch_one_result" || got[2].CallPath != "screentest_sequence -> _handle_slurm_node_action" {
			t.Fatalf("ClassifyTargets call paths = [%q %q], want observed parent paths", got[0].CallPath, got[2].CallPath)
		}
	})

	t.Run("deduplicates command carriers by subcommand", func(t *testing.T) {
		targets := []*CallTreeNode{
			{
				FunctionName:  "ssh.bash",
				CallSeqID:     1,
				CallEventData: []byte(`{"details":{"args":["node-a","sudo systemctl stop slurmd"]}}`),
			},
			{
				FunctionName:  "ssh.bash",
				CallSeqID:     2,
				CallEventData: []byte(`{"details":{"args":["node-b","sudo systemctl stop slurmd"]}}`),
			},
			{
				FunctionName:  "ssh.bash",
				CallSeqID:     3,
				CallEventData: []byte(`{"details":{"args":["node-c","sudo systemctl start slurmd"]}}`),
			},
		}

		callCount := 0
		classifier := newTestClassifier(func(_ context.Context, args llm.ChatArgs) (*llm.ChatResult, error) {
			callCount++
			prompt := args.Messages[0].Content
			if strings.Contains(prompt, `"seq": 2`) {
				t.Fatalf("same-subcommand carrier duplicate should not be sent to llm: %s", prompt)
			}
			return &llm.ChatResult{
				Response: `{"calls":[{"seq":1,"role":"ACTION"},{"seq":3,"role":"ACTION"}]}`,
			}, nil
		})

		got, err := classifier.classifyTargets(context.Background(), targets, nil)
		if err != nil {
			t.Fatalf("ClassifyTargets returned error: %v", err)
		}
		if callCount != 1 {
			t.Fatalf("ClassifyTargets made %d llm calls, want 1", callCount)
		}
		if len(got) != 3 {
			t.Fatalf("ClassifyTargets returned %d classifications, want 3", len(got))
		}
		if got[0].Role != RoleAction || got[1].Role != RoleAction || got[2].Role != RoleAction {
			t.Fatalf("ClassifyTargets roles = [%s %s %s], want [ACTION ACTION ACTION]", got[0].Role, got[1].Role, got[2].Role)
		}
		if got[0].Subcommand == "" || got[0].Subcommand != got[1].Subcommand || got[0].Subcommand == got[2].Subcommand {
			t.Fatalf("ClassifyTargets subcommands = [%q %q %q], want first two same and third different", got[0].Subcommand, got[1].Subcommand, got[2].Subcommand)
		}
	})

	t.Run("errors when llm is required but missing", func(t *testing.T) {
		classifier := newClassifier(nil, "standard")
		_, err := classifier.classifyTargets(context.Background(), []*CallTreeNode{
			{FunctionName: "func_a", CallSeqID: 1},
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "llm not configured") {
			t.Fatalf("ClassifyTargets error=%v, want llm not configured error", err)
		}
	})
}
