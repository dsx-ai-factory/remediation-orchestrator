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
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/llmclient"
)

// ModuleConfig holds everything needed to talk to a configured
// /chat/completions API and decide which model ladder should service a given
// capability request. It is loaded from the [modules.llm] TOML section.
type ModuleConfig struct {
	APIKey  string `toml:"api_key"`
	BaseURL string `toml:"base_url"`

	Capabilities      map[string][]string `toml:"capabilities"`
	DefaultCapability string              `toml:"default_capability"`
	DefaultModel      string              `toml:"default_model"`

	Temperature     float32 `toml:"temperature"`
	TopP            float32 `toml:"top_p"`
	MaxTokens       *int    `toml:"max_tokens"`
	ReasoningEffort string  `toml:"reasoning_effort"`
}

func (c ModuleConfig) Validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("api_key is required")
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("base_url is required")
	}
	if c.ReasoningEffort != "" {
		switch c.ReasoningEffort {
		case "low", "medium", "high", "minimal":
		default:
			return fmt.Errorf("reasoning_effort must be one of [low medium high minimal], got %q", c.ReasoningEffort)
		}
	}
	if len(c.Capabilities) > 0 && c.DefaultCapability != "" {
		if _, ok := c.Capabilities[c.DefaultCapability]; !ok {
			return fmt.Errorf("default_capability %q not found in capabilities", c.DefaultCapability)
		}
	}
	if len(c.Capabilities) == 0 && c.DefaultModel == "" {
		return fmt.Errorf("either capabilities must be set or default_model must be set")
	}
	return nil
}

func (c ModuleConfig) WithDefaults() ModuleConfig {
	cfg := c
	if cfg.MaxTokens != nil {
		v := *cfg.MaxTokens
		cfg.MaxTokens = &v
	}
	if cfg.DefaultCapability == "" {
		cfg.DefaultCapability = "standard"
	}
	if cfg.DefaultModel == "" && cfg.Capabilities != nil {
		if ladder, ok := cfg.Capabilities[cfg.DefaultCapability]; ok && len(ladder) > 0 {
			cfg.DefaultModel = ladder[0]
		}
	}
	return cfg
}

// ResolveModels turns a capability+model request into (primary model,
// resolved capability name, full attempt ladder). An unknown capability
// falls back to DefaultCapability; an explicit model is always tried first.
func (c ModuleConfig) ResolveModels(reqCapability, reqModel string) (resolvedModel, resolvedCapability string, attemptModels []string) {
	reqCapability = strings.TrimSpace(reqCapability)
	reqModel = strings.TrimSpace(reqModel)

	capName := reqCapability
	if capName == "" {
		capName = c.DefaultCapability
	}

	var ladder []string
	var ladderOK bool
	if c.Capabilities != nil {
		ladder, ladderOK = c.Capabilities[capName]
	}
	if (!ladderOK || len(ladder) == 0) && capName != c.DefaultCapability && c.Capabilities != nil {
		if d, ok := c.Capabilities[c.DefaultCapability]; ok && len(d) > 0 {
			capName = c.DefaultCapability
			ladder = d
			ladderOK = true
		}
	}
	if !ladderOK || len(ladder) == 0 {
		capName = ""
	}

	attemptModels = llmclient.BuildAttemptList(reqModel, ladder)
	if len(attemptModels) == 0 {
		attemptModels = llmclient.BuildAttemptList(c.DefaultModel, nil)
	}

	if reqModel != "" {
		resolvedModel = reqModel
	} else if len(attemptModels) > 0 {
		resolvedModel = attemptModels[0]
	}
	resolvedCapability = capName
	return resolvedModel, resolvedCapability, attemptModels
}

// BuildChatArgs fills in Model/AttemptModels plus the sampling parameters on
// the supplied args using the requested capability+model and this config's
// defaults. Fields already set on args are preserved.
func (c ModuleConfig) BuildChatArgs(args llmclient.ChatArgs, capability, model string) llmclient.ChatArgs {
	_, resolvedCapability, ladder := c.ResolveModels(capability, model)

	args.Capability = resolvedCapability

	if len(ladder) > 0 {
		args.Model = ladder[0]
		args.AttemptModels = ladder
	}

	if args.Temperature == 0 {
		args.Temperature = c.Temperature
	}
	if args.TopP == 0 {
		args.TopP = c.TopP
	}
	if args.MaxTokens == 0 && c.MaxTokens != nil {
		args.MaxTokens = *c.MaxTokens
	}
	if args.ReasoningEffort == "" {
		if resolvedCapability == "high_reasoning" {
			args.ReasoningEffort = "high"
		} else {
			args.ReasoningEffort = c.ReasoningEffort
		}
	}
	return args
}
