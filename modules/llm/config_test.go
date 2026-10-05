// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package llm

import (
	"reflect"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/llmclient"
)

func TestModuleConfig_Validate(t *testing.T) {
	tests := []struct {
		name        string
		cfg         ModuleConfig
		wantErr     bool
		wantErrText string
	}{
		{
			name:    "missing api_key",
			cfg:     ModuleConfig{},
			wantErr: true,
		},
		{
			name: "missing capabilities and default_model",
			cfg: ModuleConfig{
				APIKey:  "key",
				BaseURL: "https://api.example.com/v1/",
			},
			wantErr: true,
		},
		{
			name: "missing base_url",
			cfg: ModuleConfig{
				APIKey:       "key",
				DefaultModel: "model",
			},
			wantErr:     true,
			wantErrText: "base_url is required",
		},
		{
			name: "valid with default_model",
			cfg: ModuleConfig{
				APIKey:       "key",
				BaseURL:      "https://api.example.com/v1/",
				DefaultModel: "model",
			},
			wantErr: false,
		},
		{
			name: "valid with capabilities",
			cfg: ModuleConfig{
				APIKey:            "key",
				BaseURL:           "https://api.example.com/v1/",
				Capabilities:      map[string][]string{"standard": {"m1"}},
				DefaultCapability: "standard",
			},
			wantErr: false,
		},
		{
			name: "invalid reasoning_effort",
			cfg: ModuleConfig{
				APIKey:          "key",
				BaseURL:         "https://api.example.com/v1/",
				DefaultModel:    "model",
				ReasoningEffort: "invalid",
			},
			wantErr: true,
		},
		{
			name: "valid reasoning_effort low",
			cfg: ModuleConfig{
				APIKey:          "key",
				BaseURL:         "https://api.example.com/v1/",
				DefaultModel:    "model",
				ReasoningEffort: "low",
			},
			wantErr: false,
		},
		{
			name: "valid reasoning_effort medium",
			cfg: ModuleConfig{
				APIKey:          "key",
				BaseURL:         "https://api.example.com/v1/",
				DefaultModel:    "model",
				ReasoningEffort: "medium",
			},
			wantErr: false,
		},
		{
			name: "valid reasoning_effort high",
			cfg: ModuleConfig{
				APIKey:          "key",
				BaseURL:         "https://api.example.com/v1/",
				DefaultModel:    "model",
				ReasoningEffort: "high",
			},
			wantErr: false,
		},
		{
			name: "default_capability not in capabilities",
			cfg: ModuleConfig{
				APIKey:            "key",
				BaseURL:           "https://api.example.com/v1/",
				Capabilities:      map[string][]string{"standard": {"m1"}},
				DefaultCapability: "missing",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.wantErrText != "" && err.Error() != tt.wantErrText {
				t.Errorf("Validate() error = %q, want %q", err, tt.wantErrText)
			}
		})
	}
}

func TestModuleConfig_WithDefaults(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:  "key",
		BaseURL: "https://api.example.com/v1/",
		Capabilities: map[string][]string{
			"standard": {"m1", "m2"},
		},
	}.WithDefaults()

	if cfg.BaseURL != "https://api.example.com/v1/" {
		t.Errorf("expected configured BaseURL to be preserved, got %q", cfg.BaseURL)
	}
	if cfg.DefaultCapability != "standard" {
		t.Errorf("expected DefaultCapability 'standard', got %q", cfg.DefaultCapability)
	}
	if cfg.DefaultModel != "m1" {
		t.Errorf("expected DefaultModel to be first model in ladder 'm1', got %q", cfg.DefaultModel)
	}
}

func TestModuleConfig_ResolveModels(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:            "k",
		BaseURL:           "http://example",
		DefaultCapability: "fast_cheap",
		DefaultModel:      "fallback",
		Capabilities: map[string][]string{
			"fast_cheap":     {"a", "b"},
			"high_reasoning": {"c"},
		},
	}.WithDefaults()

	t.Run("defaults to default_capability", func(t *testing.T) {
		_, capability, attempts := cfg.ResolveModels("", "")
		if capability != "fast_cheap" {
			t.Fatalf("capability=%q, want %q", capability, "fast_cheap")
		}
		if !reflect.DeepEqual(attempts, []string{"a", "b"}) {
			t.Fatalf("attempts=%v, want [a b]", attempts)
		}
	})

	t.Run("explicit capability wins", func(t *testing.T) {
		_, capability, attempts := cfg.ResolveModels("high_reasoning", "")
		if capability != "high_reasoning" {
			t.Fatalf("capability=%q, want %q", capability, "high_reasoning")
		}
		if !reflect.DeepEqual(attempts, []string{"c"}) {
			t.Fatalf("attempts=%v, want [c]", attempts)
		}
	})

	t.Run("unknown capability falls back to default_capability", func(t *testing.T) {
		_, capability, attempts := cfg.ResolveModels("missing", "")
		if capability != "fast_cheap" {
			t.Fatalf("capability=%q, want %q", capability, "fast_cheap")
		}
		if !reflect.DeepEqual(attempts, []string{"a", "b"}) {
			t.Fatalf("attempts=%v, want [a b]", attempts)
		}
	})

	t.Run("explicit model is tried first", func(t *testing.T) {
		_, capability, attempts := cfg.ResolveModels("fast_cheap", "b")
		if capability != "fast_cheap" {
			t.Fatalf("capability=%q, want %q", capability, "fast_cheap")
		}
		if !reflect.DeepEqual(attempts, []string{"b", "a"}) {
			t.Fatalf("attempts=%v, want [b a]", attempts)
		}
	})
}

func TestModuleConfig_ResolveModels_ExplicitModelFirst(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:            "k",
		BaseURL:           "http://example",
		DefaultCapability: "standard",
		DefaultModel:      "default-model",
		Capabilities:      map[string][]string{"standard": {"s1", "s2"}},
	}.WithDefaults()

	_, _, attempts := cfg.ResolveModels("standard", "explicit-model")
	if len(attempts) != 3 {
		t.Fatalf("expected 3 models, got %d: %v", len(attempts), attempts)
	}
	if attempts[0] != "explicit-model" {
		t.Fatalf("first model should be explicit-model, got %q", attempts[0])
	}
	if attempts[1] != "s1" || attempts[2] != "s2" {
		t.Fatalf("ladder models should follow, got %v", attempts[1:])
	}
}

func TestModuleConfig_ResolveModels_NoDuplicates(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:            "k",
		BaseURL:           "http://example",
		DefaultCapability: "standard",
		DefaultModel:      "s1",
		Capabilities:      map[string][]string{"standard": {"s1", "s2"}},
	}.WithDefaults()

	_, _, attempts := cfg.ResolveModels("standard", "s1")
	if len(attempts) != 2 {
		t.Fatalf("expected 2 models (no duplicates), got %d: %v", len(attempts), attempts)
	}
}

func TestModuleConfig_BuildChatArgs_FillsLadder(t *testing.T) {
	maxTokens := 512
	cfg := ModuleConfig{
		APIKey:            "k",
		DefaultCapability: "standard",
		Capabilities:      map[string][]string{"standard": {"m1", "m2"}},
		Temperature:       0.5,
		TopP:              0.9,
		MaxTokens:         &maxTokens,
		ReasoningEffort:   "low",
	}.WithDefaults()

	args := cfg.BuildChatArgs(llmclient.ChatArgs{
		Messages:   []llmclient.Message{{Role: "user", Content: "hi"}},
		CallerName: "test.caller",
	}, "", "")

	if args.Model != "m1" {
		t.Errorf("expected Model m1, got %q", args.Model)
	}
	if !reflect.DeepEqual(args.AttemptModels, []string{"m1", "m2"}) {
		t.Errorf("expected AttemptModels [m1 m2], got %v", args.AttemptModels)
	}
	if args.Capability != "standard" {
		t.Errorf("expected Capability standard, got %q", args.Capability)
	}
	if args.Temperature != 0.5 {
		t.Errorf("expected Temperature 0.5, got %v", args.Temperature)
	}
	if args.TopP != 0.9 {
		t.Errorf("expected TopP 0.9, got %v", args.TopP)
	}
	if args.MaxTokens != 512 {
		t.Errorf("expected MaxTokens 512, got %d", args.MaxTokens)
	}
	if args.ReasoningEffort != "low" {
		t.Errorf("expected ReasoningEffort low, got %q", args.ReasoningEffort)
	}
	if args.CallerName != "test.caller" {
		t.Errorf("CallerName was modified: got %q", args.CallerName)
	}
	if len(args.Messages) != 1 {
		t.Errorf("Messages were modified: got %v", args.Messages)
	}
}

func TestModuleConfig_BuildChatArgs_HighReasoningSetsEffort(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:            "k",
		DefaultCapability: "standard",
		Capabilities: map[string][]string{
			"standard":       {"m1"},
			"high_reasoning": {"r1"},
		},
	}.WithDefaults()

	args := cfg.BuildChatArgs(llmclient.ChatArgs{}, "high_reasoning", "")
	if args.Capability != "high_reasoning" {
		t.Errorf("expected Capability high_reasoning, got %q", args.Capability)
	}
	if args.ReasoningEffort != "high" {
		t.Errorf("expected high_reasoning capability to set ReasoningEffort=high, got %q", args.ReasoningEffort)
	}
}

func TestModuleConfig_BuildChatArgs_PreservesExplicitFields(t *testing.T) {
	cfg := ModuleConfig{
		APIKey:            "k",
		DefaultCapability: "standard",
		Capabilities:      map[string][]string{"standard": {"m1"}},
		Temperature:       0.5,
		ReasoningEffort:   "low",
	}.WithDefaults()

	incoming := llmclient.ChatArgs{
		Messages:        []llmclient.Message{{Role: "user", Content: "hi"}},
		Temperature:     0.2,
		ReasoningEffort: "medium",
	}
	args := cfg.BuildChatArgs(incoming, "", "")

	if args.Temperature != 0.2 {
		t.Errorf("expected Temperature to be preserved at 0.2, got %v", args.Temperature)
	}
	if args.ReasoningEffort != "medium" {
		t.Errorf("expected ReasoningEffort to be preserved at medium, got %q", args.ReasoningEffort)
	}
}
